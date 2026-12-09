package source

import (
	"context"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestJMRestore(t *testing.T) {
	scrambled := image.NewRGBA(image.Rect(0, 0, 2, 7))
	for row, label := range []uint8{6, 7, 4, 5, 1, 2, 3} {
		scrambled.SetRGBA(0, row, color.RGBA{R: label, A: 255})
	}
	restored := jmRestore(scrambled, 3)
	for row := range 7 {
		if got := restored.RGBAAt(0, row).R; got != uint8(row+1) {
			t.Fatalf("row %d has label %d", row, got)
		}
	}
	for _, fixture := range []struct{ id, rows int }{{220980, 10}, {268849, 10}, {268850, 6}, {421926, 14}} {
		if got := jmRows(fixture.id, "00001"); got != fixture.rows {
			t.Errorf("ID %d had %d rows, want %d", fixture.id, got, fixture.rows)
		}
	}
}

func TestLZString(t *testing.T) {
	got, err := decodeLZ64("BIUwNmD2AEDukCcwBMg=")
	if err != nil || got != "Hello world" {
		t.Fatalf("unexpected decode %q (%v)", got, err)
	}
	if _, err := decodeLZ64("!"); err == nil {
		t.Fatal("invalid stream accepted")
	}
}

func TestPicaSignature(t *testing.T) {
	got := picaSignature("/comics?page=1", "1700000000", "ABC", "GET", "public-fixture", "signing-fixture")
	const want = "fc414352ca1b25880f36a19c8c335a8b48a4a800949e107a9aa719655a7bcf59"
	if got != want {
		t.Fatal("unexpected signature for fixture")
	}
}

func TestCopyChapterPathAndPageOrder(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/comic/sample/chapter2/uuid" || r.Header.Get("Platform") != "" || r.Header.Get("Version") == "" {
			t.Errorf("unexpected chapter request")
			http.Error(w, "invalid request", 400)
			return
		}
		w.Write([]byte(`{"code":200,"results":{"chapter":{"contents":[{"url":"https://example.test/second"},{"url":"https://example.test/first"}],"words":[1,0]}}}`))
	}))
	defer server.Close()
	client, err := NewHTTPClient("", HTTPClientOptions{AllowPrivateForTest: true})
	if err != nil {
		t.Fatal(err)
	}
	adapter := copyManga{native{http: client, prefs: func(string) map[string]string { return map[string]string{"mirror": server.URL} }}}
	pages, err := adapter.PageList(context.Background(), "sample/chapter/uuid")
	if err != nil || len(pages) != 2 || !strings.HasSuffix(pages[0].ImageURL, "/first") {
		t.Fatal("page order or parsing failed", err)
	}
}

func TestBaoziAMPImageOrder(t *testing.T) {
	images := baoziImageURLs(map[string]any{"images": []any{"/1.jpg", "/2.jpg"}})
	if len(images) != 2 || images[0] != "/1.jpg" || images[1] != "/2.jpg" {
		t.Fatal("AMP image sequence changed")
	}
}
