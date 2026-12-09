package source

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"image"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	_ "golang.org/x/image/webp"
)

type jm struct{ native }

func (j *jm) PrefSchema() []PrefField {
	return append(j.native.PrefSchema(), mirrors("api_origin", "API 线路", "https://www.cdnhjk.net", "https://www.cdnutc.cc", "https://www.cdngwc.net", "https://www.cdngwc.club"), PrefField{Key: "protocol_secret", Label: "协议签名密钥", Kind: "password", Secret: true})
}

func (j *jm) api(ctx context.Context, route string, query url.Values) (any, error) {
	secret := j.setting("protocol_secret", "")
	if secret == "" {
		return nil, errors.New("JMComic protocol secret is missing")
	}
	query.Set("lang", "CN")
	var last error
	for _, base := range []string{j.setting("api_origin", "https://www.cdnhjk.net"), "https://www.cdnutc.cc", "https://www.cdngwc.net", "https://www.cdngwc.club"} {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		stamp := strconv.FormatInt(time.Now().Unix(), 10)
		digest := md5.Sum([]byte(stamp + secret))
		key := hex.EncodeToString(digest[:])
		h := map[string]string{"Token": key, "Tokenparam": stamp + ",2.1.12", "User-Agent": "okhttp/4.12.0", "Accept": "application/json"}
		b, _, err := j.http.Get(ctx, strings.TrimRight(base, "/")+"/"+route+"?"+query.Encode(), h, 8<<20)
		if err != nil {
			last = err
			continue
		}
		envelope, err := decode(b)
		if err != nil {
			last = err
			continue
		}
		if code := num(envelope["code"]); code != 200 {
			last = fmt.Errorf("JMComic API code %d", code)
			continue
		}
		data := envelope["data"]
		if encoded, ok := data.(string); ok {
			cipherText, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return nil, errors.New("invalid JMComic response encoding")
			}
			plain, err := decryptECB(cipherText, []byte(key))
			if err != nil {
				return nil, err
			}
			d := json.NewDecoder(bytes.NewReader(plain))
			d.UseNumber()
			if err = d.Decode(&data); err != nil {
				return nil, errors.New("invalid JMComic response payload")
			}
		}
		return data, nil
	}
	return nil, last
}

func decryptECB(ciphertext, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil || len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, errors.New("invalid encrypted response")
	}
	data := make([]byte, len(ciphertext))
	for i := 0; i < len(data); i += aes.BlockSize {
		block.Decrypt(data[i:], ciphertext[i:])
	}
	padding := int(data[len(data)-1])
	if padding < 1 || padding > aes.BlockSize {
		return nil, errors.New("invalid encrypted response padding")
	}
	for _, value := range data[len(data)-padding:] {
		if int(value) != padding {
			return nil, errors.New("invalid encrypted response padding")
		}
	}
	return data[:len(data)-padding], nil
}

func (j *jm) manga(data map[string]any) MangaDetails {
	id := str(data["id"])
	mirror, _ := url.Parse(j.setting("mirror", "https://jmcomic-zzz.org"))
	host := "jmcomic-zzz.org"
	if mirror != nil && mirror.Hostname() != "" {
		host = mirror.Hostname()
	}
	return MangaDetails{URL: "/album/" + id + "/", Title: html.UnescapeString(str(data["name"])), Author: strings.Join(texts(data["author"]), ", "), Description: str(data["description"]), Genres: texts(data["tags"]), Thumbnail: "https://cdn-msp." + host + "/media/albums/" + id + "_3x4.jpg"}
}
func (j *jm) listing(ctx context.Context, route string, q url.Values) (*MangaPage, error) {
	data, err := j.api(ctx, route, q)
	if err != nil {
		return nil, err
	}
	m := obj(data)
	items := arr(m["content"])
	out := &MangaPage{HasNextPage: len(items) >= 80}
	if id := str(m["redirect_aid"]); id != "" {
		item, err := j.MangaDetails(ctx, "/album/"+id+"/")
		if err != nil {
			return nil, err
		}
		out.Mangas = append(out.Mangas, *item)
		return out, nil
	}
	for _, item := range items {
		out.Mangas = append(out.Mangas, j.manga(obj(item)))
	}
	return out, nil
}
func (j *jm) Popular(ctx context.Context, p int) (*MangaPage, error) {
	return j.listing(ctx, "categories/filter", url.Values{"page": {strconv.Itoa(p)}, "c": {"0"}, "o": {"mv"}})
}
func (j *jm) Latest(ctx context.Context, p int) (*MangaPage, error) {
	return j.listing(ctx, "categories/filter", url.Values{"page": {strconv.Itoa(p)}, "c": {"0"}, "o": {"mr"}})
}
func (j *jm) Search(ctx context.Context, p int, q string) (*MangaPage, error) {
	code := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(q)), "JM")
	if _, err := strconv.Atoi(code); err == nil {
		m, err := j.MangaDetails(ctx, "/album/"+code+"/")
		if err != nil {
			return nil, err
		}
		return &MangaPage{Mangas: []MangaDetails{*m}}, nil
	}
	return j.listing(ctx, "search", url.Values{"search_query": {q}, "o": {"mr"}, "search_type": {"0"}, "page": {strconv.Itoa(p)}})
}
func jmID(raw string) (string, error) {
	parts := segments(raw)
	if len(parts) < 2 {
		return "", errors.New("invalid JMComic URL")
	}
	if _, err := strconv.Atoi(parts[1]); err != nil {
		return "", errors.New("invalid JMComic ID")
	}
	return parts[1], nil
}
func (j *jm) MangaDetails(ctx context.Context, raw string) (*MangaDetails, error) {
	id, err := jmID(raw)
	if err != nil {
		return nil, err
	}
	data, err := j.api(ctx, "album", url.Values{"id": {id}})
	if err != nil {
		return nil, err
	}
	m := j.manga(obj(data))
	m.URL = raw
	return withTitle(m)
}
func (j *jm) ChapterList(ctx context.Context, raw string) ([]ChapterInfo, error) {
	id, err := jmID(raw)
	if err != nil {
		return nil, err
	}
	data, err := j.api(ctx, "album", url.Values{"id": {id}})
	if err != nil {
		return nil, err
	}
	album := obj(data)
	series := arr(album["series"])
	date := int64(num(album["addtime"])) * 1000
	if len(series) == 0 {
		return chapterOrder([]ChapterInfo{{URL: "/photo/" + id + "/", Name: "单章节", Uploaded: date}}), nil
	}
	list := make([]ChapterInfo, 0, len(series))
	for i := len(series) - 1; i >= 0; i-- {
		ch := obj(series[i])
		prefix := fmt.Sprintf("第%d话", i+1)
		name := str(ch["name"])
		if !strings.HasPrefix(name, prefix) {
			name = strings.TrimSpace(prefix + " " + name)
		}
		c := ChapterInfo{URL: "/photo/" + str(ch["id"]), Name: name, Number: float64(i + 1)}
		if i == len(series)-1 {
			c.Uploaded = date
		}
		list = append(list, c)
	}
	return chapterOrder(list), nil
}
func (j *jm) PageList(ctx context.Context, raw string) ([]PageInfo, error) {
	id, err := jmID(raw)
	if err != nil {
		return nil, err
	}
	data, err := j.api(ctx, "comic_read", url.Values{"id": {id}, "express": {""}})
	if err != nil {
		return nil, err
	}
	var list []PageInfo
	for _, v := range arr(obj(data)["images"]) {
		if u := str(obj(v)["image"]); u != "" {
			list = append(list, PageInfo{ImageURL: u, Meta: map[string]string{"jm_chapter": id}})
		}
	}
	return nonempty(list, "JMComic pages")
}
func (j *jm) FetchImage(ctx context.Context, p PageInfo) ([]byte, string, error) {
	b, t, err := j.native.FetchImage(ctx, p)
	if err != nil {
		return nil, "", err
	}
	aid, _ := strconv.Atoi(p.Meta["jm_chapter"])
	parts := segments(p.ImageURL)
	if len(parts) >= 2 {
		if actual, e := strconv.Atoi(parts[len(parts)-2]); e == nil {
			aid = actual
		}
	}
	if p.Meta["jm_chapter"] == "" || aid < 220980 || bytes.HasPrefix(b, []byte("GIF")) {
		return b, t, nil
	}
	name := path.Base(pathOnly(p.ImageURL))
	index := strings.SplitN(name, ".", 2)[0]
	rows := jmRows(aid, index)
	config, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || config.Width < 1 || config.Height < rows || int64(config.Width)*int64(config.Height) > 50_000_000 {
		return nil, "", errors.New("invalid JMComic image dimensions")
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, "", errors.New("invalid JMComic image data")
	}
	restored := jmRestore(img, rows)
	var output bytes.Buffer
	if err = jpeg.Encode(&output, restored, &jpeg.Options{Quality: 95}); err != nil || output.Len() > ImageLimit {
		return nil, "", errors.New("could not encode restored JMComic image")
	}
	return output.Bytes(), "image/jpeg", nil
}
func jmRows(id int, index string) int {
	if id < 268850 {
		return 10
	}
	modulus := 10
	if id >= 421926 {
		modulus = 8
	}
	sum := md5.Sum([]byte(strconv.Itoa(id) + index))
	return 2*(int("0123456789abcdef"[sum[15]&15])%modulus) + 2
}
func jmRestore(img image.Image, rows int) *image.RGBA {
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	result := image.NewRGBA(image.Rect(0, 0, w, h))
	size, remainder := h/rows, h%rows
	for row := 0; row < rows; row++ {
		sourceY := h - size*(row+1) - remainder
		destinationY := size * row
		copyHeight := size
		if row == 0 {
			copyHeight += remainder
		} else {
			destinationY += remainder
		}
		draw.Draw(result, image.Rect(0, destinationY, w, destinationY+copyHeight), img, image.Pt(bounds.Min.X, bounds.Min.Y+sourceY), draw.Src)
	}
	return result
}
