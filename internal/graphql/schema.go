package graphql

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	g "github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/language/ast"
	"github.com/graphql-go/graphql/language/parser"
	"suwayomi-go/internal/auth"
	"suwayomi-go/internal/db"
	"suwayomi-go/internal/download"
	"suwayomi-go/internal/source"
)

//go:embed schema.graphql
var sdl string

type Server struct {
	DB              *db.DB
	Auth            auth.Auth
	Sources         *source.Registry
	Downloads       *download.Manager
	PrefetchChapter func(chapterID, startPage, pageCount int)
}
type authKey struct{}
type apiError struct{ message, code string }

func (e apiError) Error() string              { return e.message }
func (e apiError) Extensions() map[string]any { return map[string]any{"code": e.code} }

var unauth = apiError{"Unauthorized", "UNAUTHENTICATED"}
var missingChapter = apiError{"Chapter not found", "NOT_FOUND"}
var readonly = apiError{"Extensions are built in and repositories are read-only", "READ_ONLY"}

func (s *Server) Handler() (http.Handler, error) {
	schema, e := s.buildSchema()
	if e != nil {
		return nil, e
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "Method not allowed", 405)
			return
		}
		var req struct {
			Query, OperationName string
			Variables            map[string]any
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		if decoder.Decode(&req) != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "Invalid GraphQL request", 400)
			return
		}
		ctx := context.WithValue(r.Context(), authKey{}, s.Auth.Allowed(r))
		ctx = context.WithValue(ctx, memoKey{}, &requestMemo{})
		result := g.Do(g.Params{Schema: schema, RequestString: req.Query, OperationName: req.OperationName, VariableValues: req.Variables, Context: ctx})
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		for _, failure := range result.Errors {
			if failure.Extensions["code"] == "UNAUTHENTICATED" {
				w.WriteHeader(http.StatusUnauthorized)
				json.NewEncoder(w).Encode(map[string]any{"data": nil, "errors": result.Errors})
				return
			}
		}
		json.NewEncoder(w).Encode(result)
	}), nil
}

func stringScalar(name string) *g.Scalar {
	return g.NewScalar(g.ScalarConfig{Name: name, Serialize: func(v any) any {
		if v == nil {
			return nil
		}
		return fmt.Sprint(v)
	}, ParseValue: func(v any) any {
		if s, ok := v.(string); ok {
			return s
		}
		return nil
	}, ParseLiteral: func(v ast.Value) any {
		if s, ok := v.(*ast.StringValue); ok {
			return s.Value
		}
		return nil
	}})
}

func (s *Server) buildSchema() (g.Schema, error) {
	doc, e := parser.Parse(parser.ParseParams{Source: sdl})
	if e != nil {
		return g.Schema{}, e
	}
	types := map[string]g.Type{"Int": g.Int, "Float": g.Float, "String": g.String, "Boolean": g.Boolean, "LongString": stringScalar("LongString"), "Cursor": stringScalar("Cursor")}
	var resolveType func(ast.Type) g.Type
	resolveType = func(t ast.Type) g.Type {
		switch v := t.(type) {
		case *ast.Named:
			return types[v.Name.Value]
		case *ast.List:
			return g.NewList(resolveType(v.Type))
		case *ast.NonNull:
			return g.NewNonNull(resolveType(v.Type))
		}
		panic("unknown schema type")
	}
	for _, definition := range doc.Definitions {
		switch node := definition.(type) {
		case *ast.EnumDefinition:
			values := g.EnumValueConfigMap{}
			for _, v := range node.Values {
				values[v.Name.Value] = &g.EnumValueConfig{Value: v.Name.Value}
			}
			types[node.Name.Value] = g.NewEnum(g.EnumConfig{Name: node.Name.Value, Values: values})
		case *ast.InputObjectDefinition:
			types[node.Name.Value] = g.NewInputObject(g.InputObjectConfig{Name: node.Name.Value, Fields: g.InputObjectConfigFieldMapThunk(func() g.InputObjectConfigFieldMap {
				m := g.InputObjectConfigFieldMap{}
				for _, f := range node.Fields {
					m[f.Name.Value] = &g.InputObjectFieldConfig{Type: resolveType(f.Type)}
				}
				return m
			})})
		case *ast.ObjectDefinition:
			types[node.Name.Value] = g.NewObject(g.ObjectConfig{Name: node.Name.Value, Fields: g.FieldsThunk(func() g.Fields {
				m := g.Fields{}
				for _, f := range node.Fields {
					args := g.FieldConfigArgument{}
					for _, a := range f.Arguments {
						args[a.Name.Value] = &g.ArgumentConfig{Type: resolveType(a.Type)}
					}
					m[f.Name.Value] = &g.Field{Type: resolveType(f.Type), Args: args, Resolve: s.resolver(node.Name.Value, f.Name.Value)}
				}
				return m
			})})
		}
	}
	return g.NewSchema(g.SchemaConfig{Query: types["Query"].(*g.Object), Mutation: types["Mutation"].(*g.Object)})
}

func (s *Server) resolver(parent, field string) g.FieldResolveFn {
	return func(p g.ResolveParams) (any, error) {
		if parent == "Query" || parent == "Mutation" {
			if field != "login" && field != "refreshToken" && p.Context.Value(authKey{}) != true {
				return nil, unauth
			}
			var result any
			var e error
			if parent == "Query" {
				result, e = s.query(field, p)
			} else {
				result, e = s.mutate(field, p)
			}
			if errors.Is(e, auth.ErrUnauthorized) {
				return nil, unauth
			}
			return result, cleanError(e)
		}
		result, e := s.nested(parent, field, p)
		return result, cleanError(e)
	}
}

func cleanError(e error) error {
	if e == nil {
		return nil
	}
	var safe apiError
	if errors.As(e, &safe) {
		return safe
	}
	if errors.Is(e, source.ErrUnavailable) {
		return apiError{source.ErrUnavailable.Error(), "SOURCE_UNAVAILABLE"}
	}
	return apiError{"Request could not be completed", "INTERNAL_SERVER_ERROR"}
}

func object(v any) map[string]any { m, _ := v.(map[string]any); return m }
func integer(v any) int           { n, _ := v.(int); return n }
func text(v any) string           { s, _ := v.(string); return s }
func boolean(v any) bool          { b, _ := v.(bool); return b }
func integers(v any) []int {
	var out []int
	items, _ := v.([]any)
	for _, item := range items {
		out = append(out, integer(item))
	}
	return out
}
