package oss

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	alioss "github.com/aliyun/aliyun-oss-go-sdk/oss"
)

// fakeOSS stores objects by path and refuses unsigned requests, as a private
// bucket does.
func fakeOSS(t *testing.T) (*httptest.Server, map[string]string, map[string]string) {
	objects, acls := map[string]string{}, map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "OSS") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			objects[r.URL.Path] = string(b)
			acls[r.URL.Path] = r.Header.Get("X-Oss-Object-Acl")
		case http.MethodGet:
			b, ok := objects[r.URL.Path]
			if !ok {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusNotFound)
				io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchKey</Code></Error>`)
				return
			}
			io.WriteString(w, b)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, objects, acls
}

func TestFaceImgPrivate(t *testing.T) {
	srv, objects, acls := fakeOSS(t)
	c, err := alioss.New(srv.URL, "id", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if bucket, err = c.Bucket("bkt"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bucket = nil })

	if _, ok := FaceImgBase64(true, "330000200001010000", "张三"); ok {
		t.Fatal("missing image reported as found")
	}
	img := base64.StdEncoding.EncodeToString([]byte("jpeg bytes"))
	if _, err := UploadFaceImg(true, "330000200001010000", "张三", img); err != nil {
		t.Fatal(err)
	}
	p := "/bkt/match/330000200001010000/张三.jpg"
	if objects[p] != "jpeg bytes" || acls[p] != "private" {
		t.Fatalf("stored %q with acl %q, want the image as private (objects %v)", objects[p], acls[p], objects)
	}
	got, ok := FaceImgBase64(true, "330000200001010000", "张三")
	if !ok || got != img {
		t.Fatalf("read back %q %v, want %q", got, ok, img)
	}
	if _, ok := FaceImgBase64(false, "330000200001010000", "张三"); ok {
		t.Fatal("no_match image reported as found")
	}
}
