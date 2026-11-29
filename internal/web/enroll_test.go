package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEnrollOnceAndGuard(t *testing.T) {
	t.Setenv("UBAGENT_CONFIG_DIR", t.TempDir())
	enroll := func(key string) int {
		w := httptest.NewRecorder()
		enrollHandler(w, httptest.NewRequest("POST", "/api/enroll", strings.NewReader(`{"key":"`+key+`"}`)))
		return w.Code
	}
	remote := func(key string) int {
		r := httptest.NewRequest("GET", "/api/x", nil)
		r.RemoteAddr = "10.0.0.5:1234"
		if key != "" {
			r.Header.Set("X-UBAgent-Key", key)
		}
		w := httptest.NewRecorder()
		keyGuard(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(w, r)
		return w.Code
	}
	if c := remote(""); c != 403 {
		t.Fatalf("unclaimed remote = %d", c)
	}
	if c := enroll("short"); c != 400 {
		t.Fatalf("short key = %d", c)
	}
	k := "0123456789abcdef0123"
	if c := enroll(k); c != 200 {
		t.Fatalf("enroll = %d", c)
	}
	if c := enroll("fedcba9876543210fedc"); c != 409 {
		t.Fatalf("second enroll = %d", c)
	}
	if remote("") != 401 || remote("wrong") != 401 || remote(k) != 200 {
		t.Fatal("key guard after claim")
	}
}
