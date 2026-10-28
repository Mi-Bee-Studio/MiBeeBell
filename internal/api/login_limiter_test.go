package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func postLogin(mux http.Handler, pw string) int {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"`+pw+`"}`))
	req.RemoteAddr = "10.1.1.7:1234"
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w.Code
}

func TestLoginLimiterLocksAfterFiveFailures(t *testing.T) {
	_, mux, token := newTestAPI(t)
	_ = token
	for i := 0; i < 5; i++ {
		assert.Equal(t, http.StatusUnauthorized, postLogin(mux, "wrong"), "fail %d", i+1)
	}
	// locked now — even the CORRECT password is rejected (no oracle)
	assert.Equal(t, http.StatusTooManyRequests, postLogin(mux, "pw123"))
	// a different peer is unaffected
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"pw123"}`))
	req.RemoteAddr = "10.1.1.8:1234"
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestLoginLimiterSuccessResetsCounter(t *testing.T) {
	_, mux, _ := newTestAPI(t)
	for i := 0; i < 4; i++ {
		assert.Equal(t, http.StatusUnauthorized, postLogin(mux, "wrong"))
	}
	assert.Equal(t, http.StatusOK, postLogin(mux, "pw123")) // resets
	for i := 0; i < 4; i++ {
		assert.Equal(t, http.StatusUnauthorized, postLogin(mux, "wrong"))
	}
	assert.Equal(t, http.StatusOK, postLogin(mux, "pw123")) // still under threshold
}

func TestClientKey(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "192.168.1.5:5555"
	assert.Equal(t, "192.168.1.5", clientKey(r))
	r2 := httptest.NewRequest(http.MethodGet, "/", nil)
	r2.RemoteAddr = "@"
	assert.Equal(t, "local", clientKey(r2))
	r3 := httptest.NewRequest(http.MethodGet, "/", nil)
	r3.RemoteAddr = ""
	assert.Equal(t, "local", clientKey(r3))
	r4 := httptest.NewRequest(http.MethodGet, "/", nil)
	r4.RemoteAddr = "192.168.1.6:5555"
	r4.Header.Set("X-Forwarded-For", "172.16.0.9:80")
	assert.Equal(t, "172.16.0.9", clientKey(r4))
}
