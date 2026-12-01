package kms

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"

	awskms "github.com/aws/aws-sdk-go-v2/service/kms"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestResolveFromEnvStaticKeepsOriginalDecode(t *testing.T) {
	t.Setenv("OMNIFLUX_MASTER_KEY_PROVIDER", "static")
	t.Setenv("OMNIFLUX_MASTER_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	key, err := ResolveFromEnv(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(key) != 32 {
		t.Fatalf("key length = %d, want 32", len(key))
	}

	t.Setenv("OMNIFLUX_MASTER_KEY", "not-base64")
	_, err = ResolveFromEnv(context.Background())
	if err == nil || err.Error() != "decode OMNIFLUX_MASTER_KEY: illegal base64 data at input byte 3" {
		t.Fatalf("error = %v, want original static decode error", err)
	}
}

func TestResolveFromEnvUnknownProvider(t *testing.T) {
	t.Setenv("OMNIFLUX_MASTER_KEY_PROVIDER", "gcp_kms")
	_, err := ResolveFromEnv(context.Background())
	if err == nil || !strings.Contains(err.Error(), "unsupported OMNIFLUX_MASTER_KEY_PROVIDER") {
		t.Fatalf("error = %v, want unsupported provider", err)
	}
}

func TestResolveFromEnvVaultSuccess(t *testing.T) {
	dataKey := make([]byte, 32)
	for i := range dataKey {
		dataKey[i] = byte(i)
	}
	innerCiphertext := "vault:v1:ZW5jb2RlZA=="
	outerCiphertext := base64.StdEncoding.EncodeToString([]byte(innerCiphertext))
	var gotPath, gotToken, gotCiphertext string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotToken = r.Header.Get("X-Vault-Token")
		var request struct {
			Ciphertext string `json:"ciphertext"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		gotCiphertext = request.Ciphertext
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]string{"plaintext": base64.StdEncoding.EncodeToString(dataKey)},
		})
	}))
	defer server.Close()

	t.Setenv("OMNIFLUX_MASTER_KEY_PROVIDER", "vault_transit")
	t.Setenv("OMNIFLUX_VAULT_ADDR", server.URL)
	t.Setenv("OMNIFLUX_TRANSIT_KEY_NAME", "omniflux-master")
	t.Setenv("OMNIFLUX_VAULT_TOKEN", "root")
	t.Setenv("OMNIFLUX_MASTER_KEY_CIPHERTEXT", outerCiphertext)

	key, err := ResolveFromEnv(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(key) != 32 || key[1] != 1 {
		t.Fatalf("resolved key mismatch: %v", key)
	}
	if gotPath != "/v1/transit/decrypt/omniflux-master" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotToken != "root" {
		t.Fatalf("token header = %q", gotToken)
	}
	if gotCiphertext != innerCiphertext {
		t.Fatalf("request ciphertext = %q, want %q", gotCiphertext, innerCiphertext)
	}
}

func TestResolveFromEnvVaultTokenEnvAndFailure(t *testing.T) {
	t.Setenv("OMNIFLUX_MASTER_KEY_PROVIDER", "vault_transit")
	t.Setenv("OMNIFLUX_VAULT_ADDR", "http://127.0.0.1:1")
	t.Setenv("OMNIFLUX_TRANSIT_KEY_NAME", "omniflux-master")
	t.Setenv("OMNIFLUX_VAULT_TOKEN_ENV", "VAULT_TEST_TOKEN")
	t.Setenv("VAULT_TEST_TOKEN", "from-env")
	t.Setenv("OMNIFLUX_MASTER_KEY_CIPHERTEXT", base64.StdEncoding.EncodeToString([]byte("vault:v1:test")))

	_, err := ResolveFromEnv(context.Background())
	if err == nil || !strings.Contains(err.Error(), "vault transit decrypt") {
		t.Fatalf("error = %v, want decrypt step", err)
	}

	t.Setenv("VAULT_TEST_TOKEN", "")
	_, err = ResolveFromEnv(context.Background())
	if err == nil || !strings.Contains(err.Error(), "refers to an empty environment variable") {
		t.Fatalf("error = %v, want empty token env error", err)
	}
}

func TestWrapVaultEncryptsLocalDataKey(t *testing.T) {
	var gotPlaintext []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/transit/encrypt/omniflux-master" {
			t.Errorf("path = %q", r.URL.Path)
		}
		var request struct {
			Plaintext string `json:"plaintext"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		plaintext, err := base64.StdEncoding.DecodeString(request.Plaintext)
		if err != nil {
			t.Errorf("decode plaintext: %v", err)
		}
		gotPlaintext = plaintext
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]string{"ciphertext": "vault:v1:cipher"},
		})
	}))
	defer server.Close()

	t.Setenv("OMNIFLUX_MASTER_KEY_PROVIDER", "vault_transit")
	t.Setenv("OMNIFLUX_VAULT_ADDR", server.URL)
	t.Setenv("OMNIFLUX_TRANSIT_KEY_NAME", "omniflux-master")
	t.Setenv("OMNIFLUX_VAULT_TOKEN", "root")

	ciphertext, err := WrapFromEnv(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if string(ciphertext) != "vault:v1:cipher" {
		t.Fatalf("ciphertext = %q", ciphertext)
	}
	if len(gotPlaintext) != 32 || bytes.Equal(gotPlaintext, make([]byte, 32)) {
		t.Fatalf("plaintext length = %d, want 32 random bytes", len(gotPlaintext))
	}
}

func setAWSHttpTestEnv(t *testing.T) {
	t.Helper()
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ACCESS_KEY_ID", "test-access-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test-secret-key")
	t.Setenv("AWS_SESSION_TOKEN", "test-session-token")
}

func TestResolveAWSDecryptSuccessFailureAndShortPlaintext(t *testing.T) {
	dataKey := []byte(strings.Repeat("k", 32))
	ciphertext := []byte("aws-kms-ciphertext")
	target := ""
	mode := "success"
	var gotCiphertext []byte
	var gotKeyID string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target = r.Header.Get("X-Amz-Target")
		if r.Header.Get("Content-Type") != "application/x-amz-json-1.1" {
			t.Errorf("content type = %q", r.Header.Get("Content-Type"))
		}
		var request struct {
			CiphertextBlob []byte `json:"CiphertextBlob"`
			KeyId          string `json:"KeyId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		gotCiphertext = request.CiphertextBlob
		gotKeyID = request.KeyId
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		if mode == "fail" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"__type": "AccessDeniedException", "message": "denied"})
			return
		}
		if mode == "short" {
			_ = json.NewEncoder(w).Encode(map[string]string{
				"Plaintext": base64.StdEncoding.EncodeToString([]byte("short")),
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"Plaintext":      base64.StdEncoding.EncodeToString(dataKey),
			"CiphertextBlob": base64.StdEncoding.EncodeToString(ciphertext),
		})
	}))
	defer server.Close()

	setAWSHttpTestEnv(t)
	t.Setenv("OMNIFLUX_AWS_KMS_KEY_ID", "key-123")
	retryOnce := func(options *awskms.Options) { options.RetryMaxAttempts = 1 }
	mode = "success"
	key, err := resolveAWS(context.Background(), ciphertext, server.URL, retryOnce)
	if err != nil {
		t.Fatal(err)
	}
	if string(key) != string(dataKey) {
		t.Fatalf("plaintext = %q", key)
	}
	if target != "TrentService.Decrypt" {
		t.Fatalf("target = %q", target)
	}
	if string(gotCiphertext) != string(ciphertext) || gotKeyID != "key-123" {
		t.Fatalf("request ciphertext = %q, key ID = %q", gotCiphertext, gotKeyID)
	}

	mode = "fail"
	_, err = resolveAWS(context.Background(), ciphertext, server.URL, retryOnce)
	if err == nil || !strings.Contains(err.Error(), "AWS KMS decrypt") {
		t.Fatalf("error = %v, want decrypt failure", err)
	}

	t.Setenv("OMNIFLUX_AWS_KMS_KEY_ID", "")
	mode = "short"
	_, err = resolveAWS(context.Background(), ciphertext, server.URL, retryOnce)
	if err == nil || !strings.Contains(err.Error(), "plaintext must be exactly 32 bytes") {
		t.Fatalf("error = %v, want short plaintext error", err)
	}
}

func TestWrapAWSGenerateDataKeyRequiresKeyID(t *testing.T) {
	setAWSHttpTestEnv(t)
	t.Setenv("OMNIFLUX_AWS_KMS_KEY_ID", "")
	_, err := wrapAWS(context.Background(), "http://127.0.0.1:1")
	if err == nil || !strings.Contains(err.Error(), "OMNIFLUX_AWS_KMS_KEY_ID is required") {
		t.Fatalf("error = %v, want key ID error", err)
	}
}

func TestWrapAWSGenerateDataKeySuccess(t *testing.T) {
	dataKey := []byte(strings.Repeat("n", 32))
	ciphertext := []byte("wrapped-data-key")
	var target, gotKeyID string
	var gotNumberOfBytes int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target = r.Header.Get("X-Amz-Target")
		var request struct {
			KeyId         string `json:"KeyId"`
			NumberOfBytes int32  `json:"NumberOfBytes"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		gotKeyID = request.KeyId
		gotNumberOfBytes = request.NumberOfBytes
		_ = json.NewEncoder(w).Encode(map[string]string{
			"Plaintext":      base64.StdEncoding.EncodeToString(dataKey),
			"CiphertextBlob": base64.StdEncoding.EncodeToString(ciphertext),
		})
	}))
	defer server.Close()

	setAWSHttpTestEnv(t)
	t.Setenv("OMNIFLUX_AWS_KMS_KEY_ID", "wrap-key")
	got, err := wrapAWS(context.Background(), server.URL, func(options *awskms.Options) {
		options.RetryMaxAttempts = 1
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(ciphertext) {
		t.Fatalf("ciphertext = %q", got)
	}
	if target != "TrentService.GenerateDataKey" || gotKeyID != "wrap-key" || gotNumberOfBytes != 32 {
		t.Fatalf("target = %q, key ID = %q, bytes = %d", target, gotKeyID, gotNumberOfBytes)
	}
}

func TestMissingExternalConfiguration(t *testing.T) {
	t.Setenv("OMNIFLUX_MASTER_KEY_PROVIDER", "vault_transit")
	t.Setenv("OMNIFLUX_MASTER_KEY_CIPHERTEXT", "")
	_, err := ResolveFromEnv(context.Background())
	if err == nil || !strings.Contains(err.Error(), "OMNIFLUX_MASTER_KEY_CIPHERTEXT is required") {
		t.Fatalf("error = %v, want ciphertext error", err)
	}

	t.Setenv("OMNIFLUX_MASTER_KEY_CIPHERTEXT", base64.StdEncoding.EncodeToString([]byte("vault:v1:test")))
	_, err = ResolveFromEnv(context.Background())
	if err == nil || !strings.Contains(err.Error(), "OMNIFLUX_VAULT_ADDR is required") {
		t.Fatalf("error = %v, want Vault address error", err)
	}

	t.Setenv("OMNIFLUX_MASTER_KEY_PROVIDER", "aws_kms")
	t.Setenv("OMNIFLUX_AWS_KMS_KEY_ID", "")
	_, err = WrapFromEnv(context.Background())
	if err == nil || !strings.Contains(err.Error(), "OMNIFLUX_AWS_KMS_KEY_ID is required") {
		t.Fatalf("error = %v, want AWS key ID error", err)
	}
}

func TestWrapFromEnvRejectsStatic(t *testing.T) {
	t.Setenv("OMNIFLUX_MASTER_KEY_PROVIDER", "static")
	_, err := WrapFromEnv(context.Background())
	if err == nil || !strings.Contains(err.Error(), "master-key wrap requires") {
		t.Fatalf("error = %v, want static provider rejection", err)
	}
}
func TestResolveFromEnvVaultTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(50 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]string{"plaintext": base64.StdEncoding.EncodeToString(make([]byte, 32))},
		})
	}))
	defer server.Close()

	// 测试用短超时直接验证启动路径；生产客户端固定为 15 秒。
	previousClient := vaultHTTPClient
	vaultHTTPClient = &http.Client{Timeout: 20 * time.Millisecond}
	defer func() { vaultHTTPClient = previousClient }()

	t.Setenv("OMNIFLUX_MASTER_KEY_PROVIDER", "vault_transit")
	t.Setenv("OMNIFLUX_VAULT_ADDR", server.URL)
	t.Setenv("OMNIFLUX_TRANSIT_KEY_NAME", "omniflux-master")
	t.Setenv("OMNIFLUX_VAULT_TOKEN", "root")
	t.Setenv("OMNIFLUX_MASTER_KEY_CIPHERTEXT", base64.StdEncoding.EncodeToString([]byte("vault:v1:test")))

	_, err := ResolveFromEnv(context.Background())
	if err == nil || !strings.Contains(err.Error(), "vault transit decrypt") {
		t.Fatalf("error = %v, want wrapped Vault timeout error", err)
	}
	if !strings.Contains(err.Error(), "Client.Timeout exceeded") {
		t.Fatalf("error = %v, want HTTP client timeout", err)
	}
}
