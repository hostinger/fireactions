package github

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/google/go-github/v63/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testAppID = 12345

type fakeGitHub struct {
	*httptest.Server
	tokenRequests atomic.Int64
	tokenTTL      time.Duration
	tokenStatus   int
}

func newFakeGitHub(t *testing.T, pub *rsa.PublicKey) *fakeGitHub {
	t.Helper()

	f := &fakeGitHub{tokenTTL: time.Hour, tokenStatus: http.StatusCreated}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /orgs/acme/installation", func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, verifyAppJWT(r, pub))
		fmt.Fprint(w, `{"id": 99}`)
	})
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, verifyAppJWT(r, pub))
		n := f.tokenRequests.Add(1)
		w.WriteHeader(f.tokenStatus)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":       fmt.Sprintf("tok-%s-%d", r.PathValue("id"), n),
			"expires_at":  time.Now().Add(f.tokenTTL).UTC().Format(time.RFC3339),
			"permissions": map[string]string{"organization_self_hosted_runners": "write"},
		})
	})
	mux.HandleFunc("POST /orgs/acme/actions/runners/generate-jitconfig", func(w http.ResponseWriter, r *http.Request) {
		assert.True(t, strings.HasPrefix(r.Header.Get("Authorization"), "token tok-99-"), r.Header.Get("Authorization"))
		assert.Contains(t, strings.Join(r.Header.Values("Accept"), ","), "application/vnd.github")
		var body github.GenerateJITConfigRequest
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, "runner-1", body.Name)
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"runner": {"id": 7, "name": "runner-1"}, "encoded_jit_config": "jit"}`)
	})
	mux.HandleFunc("DELETE /orgs/acme/actions/runners/7", func(w http.ResponseWriter, r *http.Request) {
		assert.True(t, strings.HasPrefix(r.Header.Get("Authorization"), "token tok-99-"))
		w.WriteHeader(http.StatusNoContent)
	})

	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

func verifyAppJWT(r *http.Request, pub *rsa.PublicKey) error {
	parts := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
	if len(parts) != 3 {
		return fmt.Errorf("malformed JWT")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig); err != nil {
		return err
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return err
	}
	// Decoding into int64 also rejects fractional timestamps, as GitHub does.
	var c struct {
		Iat, Exp int64
		Iss      string
	}
	if err := json.Unmarshal(payload, &c); err != nil {
		return err
	}
	now := time.Now().Unix()
	if c.Iss != fmt.Sprint(testAppID) || c.Iat > now || c.Exp <= now || c.Exp-c.Iat > 600 {
		return fmt.Errorf("invalid claims: %+v (now %d)", c, now)
	}
	return nil
}

func newTestClient(t *testing.T, configure func(*fakeGitHub)) (*Client, *fakeGitHub, func(int64) *github.Client) {
	t.Helper()

	key, err := os.ReadFile("testdata/test.key")
	require.NoError(t, err)
	block, _ := pem.Decode(key)
	require.NotNil(t, block)
	var priv *rsa.PrivateKey
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		priv = k
	} else {
		k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		require.NoError(t, err)
		priv = k.(*rsa.PrivateKey)
	}

	f := newFakeGitHub(t, &priv.PublicKey)
	if configure != nil {
		configure(f)
	}
	base, err := url.Parse(f.URL + "/")
	require.NoError(t, err)

	c, err := NewClient(testAppID, string(key))
	require.NoError(t, err)
	c.BaseURL = base
	c.transport.BaseURL = f.URL

	return c, f, func(id int64) *github.Client {
		ic := c.Installation(id)
		if ic.BaseURL.String() != base.String() {
			ic.BaseURL = base
		}
		return ic
	}
}

func jitRequest() *github.GenerateJITConfigRequest {
	return &github.GenerateJITConfigRequest{Name: "runner-1", RunnerGroupID: 1, Labels: []string{"x"}}
}

func TestAuth_RunnerLifecycle(t *testing.T) {
	c, f, installation := newTestClient(t, nil)
	ctx := context.Background()

	inst, _, err := c.Apps.FindOrganizationInstallation(ctx, "acme")
	require.NoError(t, err)
	assert.Equal(t, int64(99), inst.GetID())

	jit, _, err := installation(inst.GetID()).Actions.GenerateOrgJITConfig(ctx, "acme", jitRequest())
	require.NoError(t, err)
	assert.Equal(t, "jit", jit.GetEncodedJITConfig())
	assert.Equal(t, int64(7), jit.GetRunner().GetID())

	_, err = installation(inst.GetID()).Actions.RemoveOrganizationRunner(ctx, "acme", 7)
	require.NoError(t, err)

	assert.Equal(t, int64(1), f.tokenRequests.Load(), "installation token should be cached")
}

func TestAuth_RefreshesExpiringToken(t *testing.T) {
	_, f, installation := newTestClient(t, func(f *fakeGitHub) { f.tokenTTL = 30 * time.Second })

	for i := 0; i < 2; i++ {
		_, _, err := installation(99).Actions.GenerateOrgJITConfig(context.Background(), "acme", jitRequest())
		require.NoError(t, err)
	}
	assert.Equal(t, int64(2), f.tokenRequests.Load())
}

func TestAuth_ConcurrentRunnersShareToken(t *testing.T) {
	_, f, installation := newTestClient(t, nil)
	client := installation(99)

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := client.Actions.GenerateOrgJITConfig(context.Background(), "acme", jitRequest())
			assert.NoError(t, err)
		}()
	}
	wg.Wait()
	assert.Equal(t, int64(1), f.tokenRequests.Load())
}

func TestAuth_TokenRequestRejected(t *testing.T) {
	c, _, _ := newTestClient(t, func(f *fakeGitHub) { f.tokenStatus = http.StatusUnauthorized })

	_, err := ghinstallation.NewFromAppsTransport(c.transport, 99).Token(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "401")
	assert.NotContains(t, err.Error(), "Bearer ")
}
