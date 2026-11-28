package commentimages

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestS3ImageLifecycle(t *testing.T) {
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ACCESS_KEY_ID", "image-test-access")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "image-test-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	const key = "card-comments/29a11731-837f-4eb6-84f4-d0cbf7678368"
	data := []byte{1, 2, 3, 4}
	var mu sync.Mutex
	var object []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/image-bucket/"+key || !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
			t.Errorf("unexpected S3 request %s %s", r.Method, r.URL.Path)
		}
		switch r.Method {
		case http.MethodPut:
			if r.Header.Get("Content-Type") != "image/png" {
				t.Error("S3 put did not carry image content type")
			}
			object, _ = io.ReadAll(r.Body)
			if !bytes.Equal(object, data) {
				t.Errorf("unexpected uploaded image: %v", object)
			}
		case http.MethodGet:
			if object == nil {
				http.NotFound(w, r)
			} else {
				_, _ = w.Write(object)
			}
		case http.MethodDelete:
			object = nil
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected S3 method %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	bucket, err := Open(t.Context(), "image-bucket", server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := bucket.Put(t.Context(), key, "image/png", data); err != nil {
		t.Fatal(err)
	}
	got, err := bucket.Get(t.Context(), key, len(data))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("read stored image: %v, %v", got, err)
	}
	if _, err := bucket.Get(t.Context(), key, len(data)-1); err == nil {
		t.Fatal("accepted bytes that exceeded the expected size")
	}
	if err := bucket.Delete(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if _, err := bucket.Get(t.Context(), key, len(data)); err == nil {
		t.Fatal("deleted S3 image is still readable")
	}
}
