package remoteaccess

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"
)

// A remote session grants assistant and terminal capabilities, so over TLS the
// cookie carrying it must be marked Secure. Over the loopback bind, which is
// deliberately plain HTTP, it must not be -- browsers drop Secure cookies set
// on a cleartext origin, which would break sign-in entirely.
func TestSessionCookieSecureFlagFollowsTransport(t *testing.T) {
	tests := []struct {
		name       string
		tls        bool
		wantSecure bool
	}{
		{name: "https bind marks the cookie Secure", tls: true, wantSecure: true},
		{name: "loopback http bind does not", tls: false, wantSecure: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cookie := issueSessionCookie(t, tt.tls)

			assert.Equal(t, tt.wantSecure, cookie.Secure)
			// The other flags are load-bearing too; assert them so a future
			// change to this cookie has to be deliberate.
			assert.True(t, cookie.HttpOnly)
			assert.Equal(t, http.SameSiteStrictMode, cookie.SameSite)
			assert.Equal(t, "/", cookie.Path)
		})
	}
}

func issueSessionCookie(t *testing.T, useTLS bool) *http.Cookie {
	t.Helper()

	srv, err := NewServer(Options{
		StatePath: filepath.Join(t.TempDir(), "state.json"),
		Hub:       NewHub(),
		Dispatch: func(string, *glsp.Context) (any, bool, bool, error) {
			return nil, true, true, nil
		},
	})
	require.NoError(t, err)

	handler := srv.routes("", "")
	var ts *httptest.Server
	if useTLS {
		ts = httptest.NewTLSServer(handler)
	} else {
		ts = httptest.NewServer(handler)
	}
	t.Cleanup(ts.Close)

	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client := ts.Client()
	client.Jar = jar
	if transport, ok := client.Transport.(*http.Transport); ok && transport.TLSClientConfig != nil {
		transport.TLSClientConfig.InsecureSkipVerify = true //nolint:gosec // test server cert
		transport.TLSClientConfig.MinVersion = tls.VersionTLS12
	}

	post := func(path string, body any) *http.Response {
		data, err := json.Marshal(body)
		require.NoError(t, err)
		resp, err := client.Post(ts.URL+path, "application/json", bytes.NewReader(data))
		require.NoError(t, err)
		return resp
	}

	code, _ := srv.auth.createPairingCode()
	resp := post("/api/pair", map[string]string{"code": code, "deviceName": "test phone"})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var pairResult struct {
		AttemptToken     string `json:"attemptToken"`
		ConfirmationCode string `json:"confirmationCode"`
		PairingID        string `json:"pairingId"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&pairResult))
	resp.Body.Close()
	require.NoError(t, srv.ConfirmPairing(pairResult.PairingID, pairResult.ConfirmationCode))

	resp = post("/api/pair/complete", map[string]string{"attemptToken": pairResult.AttemptToken})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var completeResult struct {
		DeviceToken string `json:"deviceToken"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&completeResult))
	resp.Body.Close()

	resp = post("/api/session", map[string]string{"deviceToken": completeResult.DeviceToken})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	defer resp.Body.Close()

	for _, cookie := range resp.Cookies() {
		if cookie.Name == SessionCookieName {
			return cookie
		}
	}
	t.Fatalf("no %s cookie was set", SessionCookieName)
	return nil
}

func TestBrowserRecoveryRequiresBothCredentialParts(t *testing.T) {
	h := newHarness(t)
	h.server.opts.Daemon = true
	code, _ := h.server.auth.createPairingCode()
	token, _, status := h.server.auth.enroll(code, "phone", "source")
	require.Equal(t, 200, status)
	session := func(body map[string]string, cookie *http.Cookie) *httptest.ResponseRecorder {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		r := httptest.NewRequest(http.MethodPost, "https://phone.example:8737/api/session", bytes.NewReader(raw))
		r.Header.Set("Amber-Browser-Recovery", "1")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.server.handleSession(w, r)
		return w
	}
	first := session(map[string]string{"deviceToken": token}, nil)
	require.Equal(t, 200, first.Code)
	var reply map[string]string
	require.NoError(t, json.Unmarshal(first.Body.Bytes(), &reply))
	proof := map[string]string{"browserProof": reply["browserProof"]}
	cookies := first.Result().Cookies()
	require.Len(t, cookies, 4)
	assert.Equal(t, "camber_remote_session_8737", cookies[1].Name)
	assert.Equal(t, "camber_device_8737", cookies[3].Name)
	recovery := cookies[2]
	assert.True(t, recovery.HttpOnly && recovery.Secure)
	assert.Equal(t, "/api/session", recovery.Path)
	assert.Equal(t, 401, session(proof, nil).Code)
	assert.Equal(t, 401, session(nil, recovery).Code)
	assert.Equal(t, 200, session(proof, recovery).Code)
	assert.Equal(t, 200, session(proof, cookies[3]).Code)
}

func TestBrowserSessionsAcrossPorts(t *testing.T) {
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	type listener struct {
		s     *Server
		base  *url.URL
		proof string
	}
	var listeners []listener
	for _, port := range []string{"8737", "8738"} {
		s := &Server{auth: newTestStore(t), opts: Options{Daemon: true}}
		code, _ := s.auth.createPairingCode()
		token, _, status := s.auth.enroll(code, "phone", "source")
		require.Equal(t, 200, status)
		base, err := url.Parse("https://phone.example:" + port + "/api/session")
		require.NoError(t, err)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", base.String(), bytes.NewBufferString(`{"deviceToken":"`+token+`"}`))
		r.Header.Set("Amber-Browser-Recovery", "1")
		s.handleSession(w, r)
		require.Equal(t, 200, w.Code)
		jar.SetCookies(base, w.Result().Cookies())
		var reply map[string]string
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &reply))
		listeners = append(listeners, listener{s, base, reply["browserProof"]})
	}
	for _, l := range listeners {
		r := httptest.NewRequest("POST", l.base.String(), bytes.NewBufferString(`{"browserProof":"`+l.proof+`"}`))
		r.Header.Set("Amber-Browser-Recovery", "1")
		for _, cookie := range jar.Cookies(l.base) {
			r.AddCookie(cookie)
		}
		_, ok := l.s.sessionDevice(r)
		assert.True(t, ok)
		w := httptest.NewRecorder()
		l.s.handleSession(w, r)
		require.Equal(t, 200, w.Code)
		jar.SetCookies(l.base, w.Result().Cookies())
	}
}
