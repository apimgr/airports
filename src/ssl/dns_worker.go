package ssl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/go-acme/lego/v4/challenge"
)

const (
	dnsProviderWorkerEnv       = "AIRPORTS_INTERNAL_DNS_PROVIDER_WORKER"
	dnsProviderWorkerMaxInput  = 1 << 20
	dnsProviderWorkerMaxOutput = 16 << 10
	dnsProviderWorkerMaxError  = 8 << 10
)

type dnsProviderWorkerRequest struct {
	Provider    string            `json:"provider"`
	Credentials map[string]string `json:"credentials"`
	Action      string            `json:"action"`
	Domain      string            `json:"domain"`
	Token       string            `json:"token"`
	KeyAuth     string            `json:"key_auth"`
}

type dnsProviderWorkerResponse struct {
	Error string `json:"error,omitempty"`
}

type contextDNSProvider interface {
	PresentContext(context.Context, string, string, string) error
	CleanUpContext(context.Context, string, string, string) error
}

type dnsProviderWorkerCommandFunc func(context.Context) (*exec.Cmd, error)

func DNSProviderWorkerRequested() bool {
	return os.Getenv(dnsProviderWorkerEnv) == "1"
}

type isolatedDNSProvider struct {
	providerName string
	credentials  map[string]string
	provider     challenge.Provider
	command      dnsProviderWorkerCommandFunc
}

func (p *isolatedDNSProvider) Present(domain, token, keyAuth string) error {
	return p.PresentContext(context.Background(), domain, token, keyAuth)
}

func (p *isolatedDNSProvider) PresentContext(ctx context.Context, domain, token, keyAuth string) error {
	return p.run(ctx, "present", domain, token, keyAuth)
}

func (p *isolatedDNSProvider) CleanUp(domain, token, keyAuth string) error {
	return p.CleanUpContext(context.Background(), domain, token, keyAuth)
}

func (p *isolatedDNSProvider) CleanUpContext(ctx context.Context, domain, token, keyAuth string) error {
	return p.run(ctx, "cleanup", domain, token, keyAuth)
}

func (p *isolatedDNSProvider) Timeout() (time.Duration, time.Duration) {
	if provider, ok := p.provider.(challenge.ProviderTimeout); ok {
		return provider.Timeout()
	}
	return time.Minute, 2 * time.Second
}

func (p *isolatedDNSProvider) Sequential() time.Duration {
	if provider, ok := p.provider.(interface{ Sequential() time.Duration }); ok {
		return provider.Sequential()
	}
	return 0
}

func (p *isolatedDNSProvider) run(ctx context.Context, action, domain, token, keyAuth string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	request := dnsProviderWorkerRequest{
		Provider:    p.providerName,
		Credentials: cloneDNSCredentials(p.credentials),
		Action:      action,
		Domain:      domain,
		Token:       token,
		KeyAuth:     keyAuth,
	}
	var input bytes.Buffer
	if err := json.NewEncoder(&input).Encode(request); err != nil {
		return fmt.Errorf("encode DNS provider worker request: %w", err)
	}
	if input.Len() > dnsProviderWorkerMaxInput {
		return errors.New("DNS provider worker request exceeds the size limit")
	}
	command := p.command
	if command == nil {
		command = newDNSProviderWorkerCommand
	}
	cmd, err := command(ctx)
	if err != nil {
		return fmt.Errorf("start DNS provider worker: %w", err)
	}
	cmd.Stdin = &input
	output := &boundedBuffer{limit: dnsProviderWorkerMaxOutput}
	cmd.Stdout = output
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("DNS provider worker failed")
	}
	if output.overflow {
		return errors.New("DNS provider worker response exceeds the size limit")
	}
	var response dnsProviderWorkerResponse
	decoder := json.NewDecoder(bytes.NewReader(output.Bytes()))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&response); err != nil {
		return errors.New("DNS provider worker returned an invalid response")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return errors.New("DNS provider worker returned trailing data")
	}
	if response.Error != "" {
		return errors.New(response.Error)
	}
	return nil
}

func RunDNSProviderWorker(input io.Reader, output io.Writer) error {
	request, err := decodeDNSProviderWorkerRequest(input)
	response := dnsProviderWorkerResponse{}
	if err != nil {
		response.Error = "invalid DNS provider worker request"
		return json.NewEncoder(output).Encode(response)
	}
	provider, err := BuildDNSProvider(request.Provider, request.Credentials)
	if err == nil {
		switch request.Action {
		case "present":
			err = provider.Present(request.Domain, request.Token, request.KeyAuth)
		case "cleanup":
			err = provider.CleanUp(request.Domain, request.Token, request.KeyAuth)
		default:
			err = errors.New("unsupported DNS provider worker action")
		}
	}
	if err != nil {
		response.Error = sanitizeDNSProviderWorkerError(err, request.Credentials)
	}
	return json.NewEncoder(output).Encode(response)
}

func decodeDNSProviderWorkerRequest(input io.Reader) (dnsProviderWorkerRequest, error) {
	var request dnsProviderWorkerRequest
	body, err := io.ReadAll(io.LimitReader(input, dnsProviderWorkerMaxInput+1))
	if err != nil {
		return request, err
	}
	if len(body) == 0 || len(body) > dnsProviderWorkerMaxInput {
		return request, errors.New("invalid DNS provider worker request size")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return request, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return request, errors.New("DNS provider worker request has trailing data")
	}
	if request.Action != "present" && request.Action != "cleanup" {
		return request, errors.New("unsupported DNS provider worker action")
	}
	return request, nil
}

func sanitizeDNSProviderWorkerError(err error, credentials map[string]string) string {
	message := sanitizeDNSProviderError(err).Error()
	secrets := make([]string, 0, len(credentials))
	for _, secret := range credentials {
		if secret != "" {
			secrets = append(secrets, secret)
		}
	}
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	for _, secret := range secrets {
		message = strings.ReplaceAll(message, secret, "[REDACTED]")
	}
	if len(message) > dnsProviderWorkerMaxError {
		message = message[:dnsProviderWorkerMaxError]
	}
	return message
}

func cloneDNSCredentials(credentials map[string]string) map[string]string {
	if credentials == nil {
		return nil
	}
	clone := make(map[string]string, len(credentials))
	for key, value := range credentials {
		clone[key] = value
	}
	return clone
}

func newDNSProviderWorkerCommand(ctx context.Context) (*exec.Cmd, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	args := []string(nil)
	if strings.HasSuffix(filepath.Base(executable), ".test") {
		args = append(args, "-test.run=^TestDNSProviderWorkerProcessHelper$")
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Env = []string{dnsProviderWorkerEnv + "=1"}
	for _, key := range []string{"HOME", "TMPDIR", "PATH", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR", "TZ"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	return cmd, nil
}

type boundedBuffer struct {
	bytes.Buffer
	limit    int
	overflow bool
}

func (buffer *boundedBuffer) Write(data []byte) (int, error) {
	if buffer.Len()+len(data) > buffer.limit {
		buffer.overflow = true
		remaining := buffer.limit - buffer.Len()
		if remaining > 0 {
			if _, err := buffer.Buffer.Write(data[:remaining]); err != nil {
				return 0, err
			}
		}
		return len(data), nil
	}
	return buffer.Buffer.Write(data)
}
