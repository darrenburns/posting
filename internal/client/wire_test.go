package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/darrenburns/posting/v3/internal/model"
	"github.com/gorilla/websocket"
)

func findWireHeader(headers []model.WireHeader, name string) (model.WireHeader, bool) {
	for _, h := range headers {
		if strings.EqualFold(h.Name, name) {
			return h, true
		}
	}
	return model.WireHeader{}, false
}

func TestHTTPWireCapturesHeadersCookiesAndBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "cookie-val", Path: "/"})
			w.WriteHeader(http.StatusOK)
			return
		}
		echo(w, r)
	}))
	defer server.Close()

	httpClient := NewHTTP("posting-wire-test", TLSSettings{})
	login := model.NewRequest()
	login.URL = server.URL + "/login"
	send(t, httpClient, login, nil)

	req := model.NewRequest()
	req.Method = model.MethodPost
	req.URL = "${BASE}/users/:id?q=${TERM}"
	req.PathParams = []model.KeyValue{{Name: "id", Value: "42", Enabled: true}}
	req.Headers = []model.KeyValue{{Name: "X-Custom", Value: "v-${ID}", Enabled: true}}
	req.Body = model.Body{Type: model.BodyRaw, Raw: `{"id":"${ID}"}`, ContentType: "application/json"}
	req.Auth = model.Auth{Type: model.AuthBearer, Token: "live-token"}
	resp := send(t, httpClient, req, map[string]string{"BASE": server.URL, "TERM": "hi", "ID": "99"})

	if resp.Wire == nil || len(resp.Wire.Hops) != 1 {
		t.Fatalf("wire = %+v, want 1 hop", resp.Wire)
	}
	hop := resp.Wire.Hops[0]
	if hop.Method != model.MethodPost || hop.URL != server.URL+"/users/42?q=hi" {
		t.Fatalf("hop request = %s %q", hop.Method, hop.URL)
	}
	if hop.RemoteAddr == "" || hop.Proto == "" || hop.StatusCode != 200 {
		t.Fatalf("hop meta = remote:%q proto:%q status:%d", hop.RemoteAddr, hop.Proto, hop.StatusCode)
	}
	if len(hop.Trace) == 0 {
		t.Fatal("expected per-hop trace events")
	}

	checks := []struct {
		name   string
		value  string
		source model.HeaderSource
	}{
		{"X-Custom", "v-99", model.HeaderSourceUser},
		{"User-Agent", "posting-wire-test", model.HeaderSourceAuto},
		{"Content-Type", "application/json", model.HeaderSourceAuto},
		{"Authorization", "Bearer live-token", model.HeaderSourceAuth},
		{"Cookie", "sid=cookie-val", model.HeaderSourceCookie},
	}
	for _, want := range checks {
		got, ok := findWireHeader(hop.Headers, want.name)
		if !ok {
			t.Errorf("missing wire header %q in %+v", want.name, hop.Headers)
			continue
		}
		if got.Value != want.value || got.Source != want.source {
			t.Errorf("header %s = (%q, %s), want (%q, %s)", want.name, got.Value, got.Source, want.value, want.source)
		}
	}
	if hop.Body == nil || hop.Body.Text != `{"id":"99"}` || hop.Body.Bytes != int64(len(`{"id":"99"}`)) {
		t.Fatalf("hop body = %+v", hop.Body)
	}
}

func TestHTTPWireMultipartSummaryWithoutFileBytes(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "doc.txt")
	if err := os.WriteFile(filePath, []byte("secret-file-payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()

	httpClient := NewHTTP("posting-wire-test", TLSSettings{})
	httpClient.Root = dir
	req := model.NewRequest()
	req.Method = model.MethodPost
	req.URL = server.URL + "/upload"
	req.Body = model.Body{
		Type: model.BodyMultipart,
		Multipart: []model.Part{
			{Type: model.PartText, Name: "title", Value: "Report", Enabled: true},
			{Type: model.PartFile, Name: "file", File: "doc.txt", Enabled: true},
		},
	}
	resp := send(t, httpClient, req, nil)
	if resp.Wire == nil || len(resp.Wire.Hops) != 1 {
		t.Fatalf("wire = %+v", resp.Wire)
	}
	hop := resp.Wire.Hops[0]
	ct, ok := findWireHeader(hop.Headers, "Content-Type")
	if !ok || !strings.HasPrefix(ct.Value, "multipart/form-data; boundary=") || ct.Source != model.HeaderSourceAuto {
		t.Fatalf("Content-Type = %+v", ct)
	}
	if hop.Body == nil || hop.Body.Type != model.BodyMultipart || hop.Body.Boundary == "" || len(hop.Body.Parts) != 2 {
		t.Fatalf("multipart body = %+v", hop.Body)
	}
	if hop.Body.Parts[0].Name != "title" || hop.Body.Parts[0].Value != "Report" {
		t.Fatalf("text part = %+v", hop.Body.Parts[0])
	}
	if hop.Body.Parts[1].Filename != "doc.txt" || hop.Body.Parts[1].Size != int64(len("secret-file-payload")) || hop.Body.Parts[1].Value != "" {
		t.Fatalf("file part = %+v", hop.Body.Parts[1])
	}
}

func TestHTTPWireRecordsRedirectsAndDowngradeNote(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("done"))
	}))
	defer plain.Close()

	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "hop1", Value: "v1"})
		http.Redirect(w, r, plain.URL+"/final", http.StatusFound)
	}))
	defer origin.Close()

	req := model.NewRequest()
	req.Method = model.MethodPost
	req.URL = origin.URL + "/start"
	req.Options.VerifySSL = false
	req.Body = model.Body{Type: model.BodyRaw, Raw: `{"go":true}`, ContentType: "application/json"}
	req.Auth = model.Auth{Type: model.AuthBearer, Token: "tok-123"}

	resp := send(t, NewHTTP("posting-test", TLSSettings{}), req, nil)
	if resp.Wire == nil || len(resp.Wire.Hops) != 2 {
		t.Fatalf("want 2 hops, got %+v", resp.Wire)
	}
	h1, h2 := resp.Wire.Hops[0], resp.Wire.Hops[1]
	if h1.Method != model.MethodPost || h1.StatusCode != 302 || h1.Body == nil || h1.TLS == "" {
		t.Fatalf("hop 1 = %+v", h1)
	}
	if len(h1.SetCookies) != 1 || h1.SetCookies[0] != "hop1" {
		t.Fatalf("hop 1 set-cookies = %v", h1.SetCookies)
	}
	if h2.Kind != model.WireHopRedirect || h2.Method != model.MethodGet || h2.StatusCode != 200 || h2.Body != nil {
		t.Fatalf("hop 2 = %+v", h2)
	}
	if _, hasAuth := findWireHeader(h2.Headers, "Authorization"); hasAuth {
		t.Fatalf("expected Authorization to be absent on downgrade hop 2: %+v", h2.Headers)
	}
	joinedNotes := strings.Join(h2.Notes, "; ")
	if !strings.Contains(joinedNotes, "Method changed POST → GET") || !strings.Contains(joinedNotes, "HTTPS → HTTP downgrade") {
		t.Fatalf("hop 2 notes = %q", joinedNotes)
	}
}

func TestHTTPWireRecordsDigestRetry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !validDigest(r, "ada", "secret", "test", "nonce1") {
			w.Header().Set("WWW-Authenticate", `Digest realm="test", nonce="nonce1", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	req := model.NewRequest()
	req.URL = server.URL + "/private"
	req.Auth = model.Auth{Type: model.AuthDigest, Username: "ada", Password: "secret"}
	resp := send(t, NewHTTP("posting-test", TLSSettings{}), req, nil)

	if resp.Wire == nil || len(resp.Wire.Hops) != 2 {
		t.Fatalf("want 2 hops for digest challenge/retry, got %+v", resp.Wire)
	}
	if resp.Wire.Hops[0].StatusCode != 401 || resp.Wire.Hops[1].Kind != model.WireHopDigestRetry || resp.Wire.Hops[1].StatusCode != 200 {
		t.Fatalf("hops = %+v", resp.Wire.Hops)
	}
	auth, ok := findWireHeader(resp.Wire.Hops[1].Headers, "Authorization")
	if !ok || !strings.HasPrefix(auth.Value, "Digest ") || auth.Source != model.HeaderSourceAuth {
		t.Fatalf("hop 2 auth = %+v", auth)
	}
}

func TestHTTPWirePreservedOnRedirectLoopFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/loop", http.StatusFound)
	}))
	defer server.Close()

	req := model.NewRequest()
	req.URL = server.URL + "/loop"
	_, err := NewHTTP("posting-test", TLSSettings{}).Send(context.Background(), Call{Request: req})
	if err == nil {
		t.Fatal("expected redirect loop error")
	}
	wire := WireOfError(err)
	if wire == nil || len(wire.Hops) != 10 {
		t.Fatalf("expected 10 hops on redirect loop failure, got %+v", wire)
	}
}

func TestGraphQLWireTagsLoweredAcceptAuto(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":{"ok":true}}`))
	}))
	defer server.Close()

	req := model.GraphQLKind.New()
	req.URL = server.URL + "/graphql"
	req.Payload = model.GraphQL{Query: "{ ok }"}
	resp := send(t, NewHTTP("posting-test", TLSSettings{}), req, nil)
	if resp.Wire == nil || len(resp.Wire.Hops) != 1 {
		t.Fatalf("wire = %+v", resp.Wire)
	}
	accept, ok := findWireHeader(resp.Wire.Hops[0].Headers, "Accept")
	if !ok || accept.Source != model.HeaderSourceAuto {
		t.Fatalf("Accept = %+v, want auto source", accept)
	}
	if resp.Wire.Hops[0].Body == nil || !strings.Contains(resp.Wire.Hops[0].Body.Text, `"query":"{ ok }"`) {
		t.Fatalf("GraphQL wire body = %+v", resp.Wire.Hops[0].Body)
	}
}

func TestWebSocketWireCapturesUpgradeHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		conn.Close()
	}))
	defer server.Close()

	h := NewHTTP("posting-ws-test", TLSSettings{})
	req := socketRequest(server)
	req.Headers = []model.KeyValue{{Name: "X-Client", Value: "posting", Enabled: true}}
	req.Auth = model.Auth{Type: model.AuthBearer, Token: "ws-secret"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := (&WebSocket{HTTP: h}).Send(ctx, Call{Request: req})
	if err != nil {
		t.Fatalf("ws send: %v", err)
	}
	if resp.Wire == nil || len(resp.Wire.Hops) != 1 {
		t.Fatalf("ws wire = %+v", resp.Wire)
	}
	hop := resp.Wire.Hops[0]
	if hop.Kind != model.WireHopWSUpgrade || hop.StatusCode != 101 || hop.RemoteAddr == "" {
		t.Fatalf("ws hop = %+v", hop)
	}
	if upg, ok := findWireHeader(hop.Headers, "Upgrade"); !ok || upg.Value != "websocket" || upg.Source != model.HeaderSourceAuto {
		t.Fatalf("Upgrade header = %+v", upg)
	}
	if auth, ok := findWireHeader(hop.Headers, "Authorization"); !ok || auth.Value != "Bearer ws-secret" || auth.Source != model.HeaderSourceAuth {
		t.Fatalf("Auth header = %+v", auth)
	}
	if x, ok := findWireHeader(hop.Headers, "X-Client"); !ok || x.Source != model.HeaderSourceUser {
		t.Fatalf("X-Client header = %+v", x)
	}
}

func TestGRPCWireCapturesMetadataAuthorityAndPayloadSize(t *testing.T) {
	address := startLibrary(t, libraryOptions{})
	req := model.GRPCKind.New()
	req.URL = address
	req.Headers = []model.KeyValue{{Name: "x-trace", Value: "req-${ID}", Enabled: true}}
	req.Auth = model.Auth{Type: model.AuthBearer, Token: "grpc-tok"}
	req.Payload = model.GRPC{
		Method:    "library.v1.Library/GetBook",
		Message:   `{"isbn": "${ID}"}`,
		Authority: "books.internal",
		Protos:    model.ProtoSet{Files: []string{"testdata/library.proto"}},
	}
	g := NewGRPC("posting-grpc-test", TLSSettings{}, "")
	resp, err := g.Send(context.Background(), Call{Request: req, Variables: map[string]string{"ID": "978-0"}})
	if err != nil {
		t.Fatalf("grpc send: %v", err)
	}
	if resp.Wire == nil || len(resp.Wire.Hops) != 1 {
		t.Fatalf("grpc wire = %+v", resp.Wire)
	}
	hop := resp.Wire.Hops[0]
	if hop.Kind != model.WireHopGRPCCall || hop.RPCMethod != "/library.v1.Library/GetBook" || hop.Authority != "books.internal" || hop.RemoteAddr == "" {
		t.Fatalf("grpc hop = %+v", hop)
	}
	if auth, ok := findWireHeader(hop.Headers, "authorization"); !ok || auth.Value != "Bearer grpc-tok" || auth.Source != model.HeaderSourceAuth {
		t.Fatalf("grpc auth = %+v", auth)
	}
	if tr, ok := findWireHeader(hop.Headers, "x-trace"); !ok || tr.Value != "req-978-0" || tr.Source != model.HeaderSourceUser {
		t.Fatalf("grpc x-trace = %+v", tr)
	}
	if hop.Body == nil || hop.Body.Bytes <= 0 || !strings.Contains(hop.Body.Text, `"isbn": "978-0"`) {
		t.Fatalf("grpc wire body = %+v", hop.Body)
	}
}
