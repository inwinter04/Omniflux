// Package kms 负责把主密钥环境配置解析成只在内存使用的 32 字节数据密钥。
package kms

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	awskms "github.com/aws/aws-sdk-go-v2/service/kms"
)

const (
	dataKeyLength         = 32
	providerEnv           = "OMNIFLUX_MASTER_KEY_PROVIDER"
	ciphertextEnv         = "OMNIFLUX_MASTER_KEY_CIPHERTEXT"
	vaultAddrEnv          = "OMNIFLUX_VAULT_ADDR"
	vaultTokenEnv         = "OMNIFLUX_VAULT_TOKEN"
	vaultTokenNameEnv     = "OMNIFLUX_VAULT_TOKEN_ENV"
	vaultKeyNameEnv       = "OMNIFLUX_TRANSIT_KEY_NAME"
	awsKeyIDEnv           = "OMNIFLUX_AWS_KMS_KEY_ID"
	vaultTokenHeader      = "X-Vault-Token"
	vaultDecryptOperation = "decrypt"
	vaultEncryptOperation = "encrypt"
)

// Vault Transit 请求必须独立于 http.DefaultClient，避免启动配置解析被不可达服务无限阻塞。
const vaultRequestTimeout = 15 * time.Second

var vaultHTTPClient = &http.Client{Timeout: vaultRequestTimeout}

// ResolveFromEnv 按 provider 解析主密钥；static 保持 config.Load 原有行为。
func ResolveFromEnv(ctx context.Context) ([]byte, error) {
	switch provider := os.Getenv(providerEnv); provider {
	case "", "static":
		return resolveStatic()
	case "vault_transit":
		ciphertext, err := decodeCiphertext(provider)
		if err != nil {
			return nil, err
		}
		return resolveVault(ctx, ciphertext)
	case "aws_kms":
		ciphertext, err := decodeCiphertext(provider)
		if err != nil {
			return nil, err
		}
		return resolveAWS(ctx, ciphertext, "")
	default:
		return nil, fmt.Errorf("unsupported %s %q", providerEnv, provider)
	}
}

// WrapFromEnv 生成新的 32 字节数据密钥并返回 provider 密文；Vault 密文是未 Base64 的 vault:v1:... 字符串字节。
func WrapFromEnv(ctx context.Context) ([]byte, error) {
	switch provider := os.Getenv(providerEnv); provider {
	case "vault_transit":
		return wrapVault(ctx)
	case "aws_kms":
		return wrapAWS(ctx, "")
	case "", "static":
		return nil, errors.New("master-key wrap requires OMNIFLUX_MASTER_KEY_PROVIDER=vault_transit or aws_kms")
	default:
		return nil, fmt.Errorf("unsupported %s %q", providerEnv, provider)
	}
}

func resolveStatic() ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(os.Getenv("OMNIFLUX_MASTER_KEY"))
	if err != nil {
		return nil, fmt.Errorf("decode OMNIFLUX_MASTER_KEY: %w", err)
	}
	if len(key) != dataKeyLength {
		return nil, errors.New("OMNIFLUX_MASTER_KEY must decode to exactly 32 bytes")
	}
	return key, nil
}

func resolveVault(ctx context.Context, ciphertext []byte) ([]byte, error) {
	addr, token, keyName, err := vaultConfig()
	if err != nil {
		return nil, err
	}
	var payload struct {
		Data struct {
			Plaintext string `json:"plaintext"`
		} `json:"data"`
	}
	request := map[string]string{"ciphertext": string(ciphertext)}
	if err := vaultTransitRequest(ctx, addr, token, keyName, vaultDecryptOperation, request, &payload); err != nil {
		return nil, fmt.Errorf("vault transit decrypt: %w", err)
	}
	key, err := base64.StdEncoding.DecodeString(payload.Data.Plaintext)
	if err != nil {
		return nil, fmt.Errorf("vault transit decrypt: decode plaintext: %w", err)
	}
	if len(key) != dataKeyLength {
		return nil, fmt.Errorf("vault transit decrypt: plaintext must be exactly %d bytes", dataKeyLength)
	}
	return key, nil
}

func wrapVault(ctx context.Context) ([]byte, error) {
	addr, token, keyName, err := vaultConfig()
	if err != nil {
		return nil, err
	}
	dataKey := make([]byte, dataKeyLength)
	if _, err := rand.Read(dataKey); err != nil {
		return nil, fmt.Errorf("generate data key: %w", err)
	}
	var payload struct {
		Data struct {
			Ciphertext string `json:"ciphertext"`
		} `json:"data"`
	}
	request := map[string]string{"plaintext": base64.StdEncoding.EncodeToString(dataKey)}
	if err := vaultTransitRequest(ctx, addr, token, keyName, vaultEncryptOperation, request, &payload); err != nil {
		return nil, fmt.Errorf("vault transit encrypt: %w", err)
	}
	if payload.Data.Ciphertext == "" {
		return nil, errors.New("vault transit encrypt: empty ciphertext")
	}
	return []byte(payload.Data.Ciphertext), nil
}

func resolveAWS(ctx context.Context, ciphertext []byte, endpoint string, optFns ...func(*awskms.Options)) ([]byte, error) {
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}
	options := append([]func(*awskms.Options){awsEndpointOption(endpoint)}, optFns...)
	client := awskms.NewFromConfig(awsCfg, options...)
	input := &awskms.DecryptInput{CiphertextBlob: ciphertext}
	if keyID := os.Getenv(awsKeyIDEnv); keyID != "" {
		input.KeyId = &keyID
	}
	output, err := client.Decrypt(ctx, input)
	if err != nil {
		return nil, fmt.Errorf("AWS KMS decrypt: %w", err)
	}
	if len(output.Plaintext) != dataKeyLength {
		return nil, fmt.Errorf("AWS KMS decrypt: plaintext must be exactly %d bytes", dataKeyLength)
	}
	return output.Plaintext, nil
}

func wrapAWS(ctx context.Context, endpoint string, optFns ...func(*awskms.Options)) ([]byte, error) {
	keyID := os.Getenv(awsKeyIDEnv)
	if keyID == "" {
		return nil, fmt.Errorf("%s is required for master-key wrap", awsKeyIDEnv)
	}
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}
	options := append([]func(*awskms.Options){awsEndpointOption(endpoint)}, optFns...)
	client := awskms.NewFromConfig(awsCfg, options...)
	numberOfBytes := int32(dataKeyLength)
	output, err := client.GenerateDataKey(ctx, &awskms.GenerateDataKeyInput{
		KeyId:         &keyID,
		NumberOfBytes: &numberOfBytes,
	})
	if err != nil {
		return nil, fmt.Errorf("AWS KMS generate data key: %w", err)
	}
	if len(output.Plaintext) != dataKeyLength {
		return nil, fmt.Errorf("AWS KMS generate data key: plaintext must be exactly %d bytes", dataKeyLength)
	}
	return output.CiphertextBlob, nil
}

func awsEndpointOption(endpoint string) func(*awskms.Options) {
	return func(options *awskms.Options) {
		if endpoint != "" {
			options.BaseEndpoint = &endpoint
		}
	}
}

func vaultConfig() (addr, token, keyName string, err error) {
	addr = os.Getenv(vaultAddrEnv)
	if addr == "" {
		return "", "", "", fmt.Errorf("%s is required", vaultAddrEnv)
	}
	keyName = os.Getenv(vaultKeyNameEnv)
	if keyName == "" {
		return "", "", "", fmt.Errorf("%s is required", vaultKeyNameEnv)
	}
	token = os.Getenv(vaultTokenEnv)
	tokenEnvName := os.Getenv(vaultTokenNameEnv)
	switch {
	case token != "" && tokenEnvName != "":
		return "", "", "", fmt.Errorf("%s and %s cannot both be set", vaultTokenEnv, vaultTokenNameEnv)
	case token == "" && tokenEnvName == "":
		return "", "", "", fmt.Errorf("%s or %s is required", vaultTokenEnv, vaultTokenNameEnv)
	case token == "":
		token = os.Getenv(tokenEnvName)
		if token == "" {
			return "", "", "", fmt.Errorf("%s=%q refers to an empty environment variable", vaultTokenNameEnv, tokenEnvName)
		}
	}
	return addr, token, keyName, nil
}

func vaultTransitRequest(ctx context.Context, addr, token, keyName, operation string, request, response any) error {
	endpoint := fmt.Sprintf("%s/v1/transit/%s/%s", strings.TrimSuffix(addr, "/"), url.PathEscape(operation), url.PathEscape(keyName))
	body, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(vaultTokenHeader, token)
	resp, err := vaultHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("call endpoint: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// 错误正文可能回显请求细节，只保留状态码，避免密文和令牌进入日志。
		return fmt.Errorf("endpoint returned status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(response); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func decodeCiphertext(provider string) ([]byte, error) {
	value := os.Getenv(ciphertextEnv)
	if value == "" {
		return nil, fmt.Errorf("%s is required for %s", ciphertextEnv, provider)
	}
	ciphertext, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", ciphertextEnv, err)
	}
	return ciphertext, nil
}
