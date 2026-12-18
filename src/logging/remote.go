package logging

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// RemoteEvent is a sanitized log event queued for remote delivery.
type RemoteEvent struct {
	Stream string
	Level  string
	Line   string
	Time   time.Time
}

// LokiConfig configures the asynchronous Loki push sink.
type LokiConfig struct {
	Enabled, Debug                                      bool
	URL, Tenant, Environment, Token, Username, Password string
	QueueSize                                           int
	Client                                              *http.Client
}

// SyslogConfig configures an asynchronous RFC 5424 remote sink.
type SyslogConfig struct {
	Enabled, ForwardDebug, TLSVerifyPeer             bool
	Address, Transport, AppName                      string
	Facility                                         int
	QueueSize                                        int
	ConfigDir, CAFile, ClientCertFile, ClientKeyFile string
}

// RemoteConfig describes independent Loki and syslog sinks.
type RemoteConfig struct {
	Loki    LokiConfig
	Syslog  SyslogConfig
	Secrets []string
}

// DeliveryStatus is the secret-free Loki status contract.
type DeliveryStatus struct {
	Enabled         bool       `json:"enabled"`
	State           string     `json:"state"`
	QueueDepth      int        `json:"queue_depth"`
	LastSuccessAt   *time.Time `json:"last_success_at"`
	LastFailureCode *string    `json:"last_failure_code"`
}

type remoteSink struct {
	queue   chan RemoteEvent
	dropped atomic.Uint64
	send    func(context.Context, []RemoteEvent) error
	mu      sync.Mutex
	status  DeliveryStatus
}

// RemoteDelivery owns isolated bounded queues and workers.
type RemoteDelivery struct {
	loki, syslog           *remoteSink
	secrets                []string
	lokiDebug, syslogDebug bool
	stop                   chan struct{}
	once                   sync.Once
	enqueueMu              sync.RWMutex
	closed                 bool
	workers                sync.WaitGroup
	shutdownCtx            context.Context
	shutdownCancel         context.CancelFunc
	dropWarnMu             sync.Mutex
	lastDropWarning        time.Time
}

// NewRemoteDelivery validates enabled sinks and starts their workers.
func NewRemoteDelivery(cfg RemoteConfig) (*RemoteDelivery, error) {
	shutdownCtx, shutdownCancel := context.WithCancel(context.Background())
	d := &RemoteDelivery{
		secrets:   append([]string(nil), cfg.Secrets...),
		lokiDebug: cfg.Loki.Debug, syslogDebug: cfg.Syslog.ForwardDebug,
		stop: make(chan struct{}), shutdownCtx: shutdownCtx, shutdownCancel: shutdownCancel,
	}
	if cfg.Loki.Enabled {
		if err := validateLokiURL(cfg.Loki.URL); err != nil {
			return nil, err
		}
		if cfg.Loki.QueueSize <= 0 {
			cfg.Loki.QueueSize = 10000
		}
		client := cfg.Loki.Client
		if client == nil {
			client = &http.Client{Timeout: 10 * time.Second}
		}
		client, err := pinLokiClient(client, cfg.Loki.URL)
		if err != nil {
			return nil, err
		}
		d.loki = newRemoteSink(cfg.Loki.QueueSize, func(ctx context.Context, events []RemoteEvent) error {
			return pushLoki(ctx, client, cfg.Loki, events)
		})
	}
	if cfg.Syslog.Enabled {
		if cfg.Syslog.QueueSize <= 0 {
			cfg.Syslog.QueueSize = 10000
		}
		sendOne, err := syslogSender(cfg.Syslog)
		if err != nil {
			return nil, err
		}
		d.syslog = newRemoteSink(cfg.Syslog.QueueSize, func(ctx context.Context, events []RemoteEvent) error {
			for _, event := range events {
				if err := sendOne(ctx, event); err != nil {
					return err
				}
			}
			return nil
		})
	}
	for _, sink := range []*remoteSink{d.loki, d.syslog} {
		if sink != nil {
			d.workers.Add(1)
			go d.run(sink)
		}
	}
	return d, nil
}

func newRemoteSink(size int, send func(context.Context, []RemoteEvent) error) *remoteSink {
	return &remoteSink{queue: make(chan RemoteEvent, size), send: send, status: DeliveryStatus{Enabled: true, State: "idle"}}
}

// Enqueue returns immediately; each full queue drops its newest event.
func (d *RemoteDelivery) Enqueue(stream, level, line string, at time.Time) {
	if d == nil {
		return
	}
	d.enqueueMu.RLock()
	defer d.enqueueMu.RUnlock()
	if d.closed {
		return
	}
	e := RemoteEvent{Stream: stream, Level: level, Line: redactRemote(line, d.secrets), Time: at}
	if e.Time.IsZero() {
		e.Time = time.Now().UTC()
	}
	for _, sink := range []*remoteSink{d.loki, d.syslog} {
		if sink == nil || (stream == "debug" && ((sink == d.loki && !d.lokiDebug) || (sink == d.syslog && !d.syslogDebug))) {
			continue
		}
		select {
		case sink.queue <- e:
		default:
			sink.dropped.Add(1)
			sink.setFailure("queue_full")
			d.warnDropped()
		}
	}
}

func (d *RemoteDelivery) warnDropped() {
	d.dropWarnMu.Lock()
	defer d.dropWarnMu.Unlock()
	if time.Since(d.lastDropWarning) < time.Minute {
		return
	}
	d.lastDropWarning = time.Now()
	go warnf("remote log queue full; newest event dropped")
}

func (d *RemoteDelivery) run(sink *remoteSink) {
	defer d.workers.Done()
	for {
		select {
		case <-d.stop:
			d.drain(sink)
			return
		case event := <-sink.queue:
			events := make([]RemoteEvent, 0, 1000)
			events = append(events, event)
			flush := time.NewTimer(time.Second)
			stopping := false
		collect:
			for len(events) < 1000 {
				select {
				case next := <-sink.queue:
					events = append(events, next)
				case <-flush.C:
					break collect
				case <-d.stop:
					flush.Stop()
					stopping = true
					break collect
				}
			}
			if !flush.Stop() {
				select {
				case <-flush.C:
				default:
				}
			}
			d.deliver(sink, events)
			if stopping {
				d.drain(sink)
				return
			}
		}
	}
}

func (d *RemoteDelivery) deliver(sink *remoteSink, events []RemoteEvent) {
	sink.setState("sending")
	delay := 100 * time.Millisecond
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		if d.shutdownCtx.Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(d.shutdownCtx, 15*time.Second)
		err = sink.send(ctx, events)
		cancel()
		if err == nil {
			break
		}
		if attempt < 3 {
			time.Sleep(delay)
			delay *= 2
		}
	}
	if err != nil {
		sink.setFailure("delivery_failed")
	} else {
		sink.success()
	}
}

func (d *RemoteDelivery) drain(sink *remoteSink) {
	for {
		if d.shutdownCtx.Err() != nil {
			return
		}
		events := make([]RemoteEvent, 0, 1000)
		for len(events) < cap(events) {
			select {
			case event := <-sink.queue:
				events = append(events, event)
			default:
				if len(events) > 0 {
					d.deliver(sink, events)
				}
				return
			}
		}
		d.deliver(sink, events)
	}
}

// DroppedEvents reports the combined dropped-event count.
func (d *RemoteDelivery) DroppedEvents() uint64 {
	if d == nil {
		return 0
	}
	var count uint64
	if d.loki != nil {
		count += d.loki.dropped.Load()
	}
	if d.syslog != nil {
		count += d.syslog.dropped.Load()
	}
	return count
}

// LokiStatus returns the read-only, secret-free delivery status.
func (d *RemoteDelivery) LokiStatus() DeliveryStatus {
	if d == nil || d.loki == nil {
		return DeliveryStatus{State: "disabled"}
	}
	return d.loki.snapshot()
}

// Close stops all workers.
func (d *RemoteDelivery) Close() {
	if d != nil {
		d.once.Do(func() {
			d.enqueueMu.Lock()
			d.closed = true
			close(d.stop)
			d.enqueueMu.Unlock()
		})
		done := make(chan struct{})
		go func() {
			d.workers.Wait()
			close(done)
		}()
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		}
		d.shutdownCancel()
	}
}

func (s *remoteSink) setState(state string) {
	s.mu.Lock()
	s.status.State, s.status.QueueDepth = state, len(s.queue)
	s.mu.Unlock()
}

func (s *remoteSink) setFailure(code string) {
	s.mu.Lock()
	s.status.State, s.status.QueueDepth = "error", len(s.queue)
	s.status.LastFailureCode = &code
	s.mu.Unlock()
}

func (s *remoteSink) success() {
	s.mu.Lock()
	now := time.Now().UTC()
	s.status.State, s.status.LastSuccessAt, s.status.LastFailureCode, s.status.QueueDepth = "idle", &now, nil, len(s.queue)
	s.mu.Unlock()
}

func (s *remoteSink) snapshot() DeliveryStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.QueueDepth = len(s.queue)
	return s.status
}

func validateLokiURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.HasSuffix(u.Path, "/loki/api/v1/push") {
		return fmt.Errorf("logging: Loki URL must be a full push URL ending /loki/api/v1/push")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return fmt.Errorf("logging: Loki URL scheme must be HTTPS or private-network HTTP")
	}
	return nil
}

func pinLokiClient(client *http.Client, rawURL string) (*http.Client, error) {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("logging: resolve Loki host: %w", err)
	}
	ips := make([]net.IP, 0, len(addresses))
	for _, address := range addresses {
		ip := address.IP
		if ip == nil || forbiddenLokiAddress(ip) {
			return nil, fmt.Errorf("logging: Loki host resolves to a disallowed address")
		}
		if u.Scheme == "http" && !ip.IsLoopback() && !ip.IsPrivate() {
			return nil, fmt.Errorf("logging: Loki HTTP URL requires loopback or private-network addresses")
		}
		ips = append(ips, ip)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("logging: Loki host resolved to no addresses")
	}
	var transport *http.Transport
	if client.Transport == nil {
		transport = http.DefaultTransport.(*http.Transport).Clone()
	} else if configured, ok := client.Transport.(*http.Transport); ok {
		transport = configured.Clone()
	} else {
		return nil, fmt.Errorf("logging: custom Loki transport cannot enforce resolved-address pinning")
	}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		dialHost, dialPort, err := net.SplitHostPort(address)
		if err != nil || !strings.EqualFold(dialHost, host) || dialPort != port {
			return nil, fmt.Errorf("logging: Loki transport refused an unexpected destination")
		}
		dialer := net.Dialer{Timeout: 5 * time.Second}
		var dialErr error
		for _, ip := range ips {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			dialErr = err
		}
		return nil, dialErr
	}
	copy := *client
	copy.Transport = transport
	return &copy, nil
}

func forbiddenLokiAddress(ip net.IP) bool {
	if ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	_, cgnat, _ := net.ParseCIDR("100.64.0.0/10")
	return cgnat.Contains(ip) || ip.Equal(net.ParseIP("168.63.129.16")) || ip.Equal(net.ParseIP("fd00:ec2::254"))
}

func pushLoki(ctx context.Context, client *http.Client, cfg LokiConfig, events []RemoteEvent) error {
	streams := make(map[string]map[string]any)
	for _, event := range events {
		labels, _ := json.Marshal(map[string]string{"service": "airports", "environment": safeLabel(cfg.Environment), "level": safeLabel(event.Level)})
		key := string(labels)
		stream := streams[key]
		if stream == nil {
			stream = map[string]any{"stream": json.RawMessage(labels), "values": make([][]string, 0, len(events))}
			streams[key] = stream
		}
		values := stream["values"].([][]string)
		values = append(values, []string{strconv.FormatInt(event.Time.UnixNano(), 10), event.Line})
		stream["values"] = values
	}
	ordered := make([]any, 0, len(streams))
	for _, stream := range streams {
		ordered = append(ordered, stream)
	}
	body, err := json.Marshal(map[string]any{"streams": ordered})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.Tenant != "" {
		req.Header.Set("X-Scope-OrgID", cfg.Tenant)
	}
	if cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
	} else if cfg.Username != "" || cfg.Password != "" {
		req.SetBasicAuth(cfg.Username, cfg.Password)
	}
	safeClient := *client
	safeClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := safeClient.Do(req)
	if err != nil {
		return err
	}
	closeErr := resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("loki status %d", resp.StatusCode)
	}
	if closeErr != nil {
		return fmt.Errorf("close Loki response: %w", closeErr)
	}
	return nil
}

func safeLabel(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "default"
	}
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, value)
}

func redactRemote(line string, secrets []string) string {
	for _, secret := range secrets {
		if secret != "" {
			line = strings.ReplaceAll(line, secret, "[REDACTED]")
		}
	}
	return line
}

func syslogSender(cfg SyslogConfig) (func(context.Context, RemoteEvent) error, error) {
	transport := strings.ToLower(cfg.Transport)
	if transport == "" {
		transport = "udp"
	}
	if transport != "udp" && transport != "tcp" && transport != "tls" {
		return nil, fmt.Errorf("logging: syslog transport must be udp, tcp, or tls")
	}
	if cfg.Facility < 0 || cfg.Facility > 23 {
		return nil, fmt.Errorf("logging: syslog facility must be 0..23")
	}
	if cfg.Address == "" {
		return nil, fmt.Errorf("logging: syslog address is required")
	}
	host, port, err := net.SplitHostPort(cfg.Address)
	if err != nil {
		host = cfg.Address
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
		} else if net.ParseIP(host) == nil && strings.Contains(host, ":") {
			return nil, fmt.Errorf("logging: invalid syslog address")
		}
		port = "514"
		if transport == "tls" {
			port = "6514"
		}
	}
	portNumber, err := strconv.Atoi(port)
	if host == "" || err != nil || portNumber < 1 || portNumber > 65535 {
		return nil, fmt.Errorf("logging: invalid syslog host or port")
	}
	address := net.JoinHostPort(host, port)
	var tlsConfig *tls.Config
	if transport == "tls" {
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host, InsecureSkipVerify: !cfg.TLSVerifyPeer}
		if cfg.CAFile != "" {
			pem, err := readSSLConfigFile(cfg.ConfigDir, cfg.CAFile)
			if err != nil {
				return nil, fmt.Errorf("logging: read syslog CA: %w", err)
			}
			roots := x509.NewCertPool()
			if !roots.AppendCertsFromPEM(pem) {
				return nil, fmt.Errorf("logging: invalid syslog CA")
			}
			tlsConfig.RootCAs = roots
		}
		if cfg.ClientCertFile != "" || cfg.ClientKeyFile != "" {
			if cfg.ClientCertFile == "" || cfg.ClientKeyFile == "" {
				return nil, fmt.Errorf("logging: both syslog client certificate and key are required")
			}
			certPath, err := sslConfigPath(cfg.ConfigDir, cfg.ClientCertFile)
			if err != nil {
				return nil, err
			}
			keyPath, err := sslConfigPath(cfg.ConfigDir, cfg.ClientKeyFile)
			if err != nil {
				return nil, err
			}
			if err := os.Chmod(keyPath, 0600); err != nil {
				return nil, fmt.Errorf("logging: secure syslog client key: %w", err)
			}
			cert, err := tls.LoadX509KeyPair(certPath, keyPath)
			if err != nil {
				return nil, err
			}
			tlsConfig.Certificates = []tls.Certificate{cert}
		}
	}
	return func(ctx context.Context, event RemoteEvent) (returnErr error) {
		message := formatRFC5424(cfg, event)
		network := transport
		if network == "tls" {
			network = "tcp"
		}
		conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, address)
		if err != nil {
			return err
		}
		defer func() {
			if closeErr := conn.Close(); returnErr == nil && closeErr != nil {
				returnErr = closeErr
			}
		}()
		if deadline, ok := ctx.Deadline(); ok {
			if err := conn.SetDeadline(deadline); err != nil {
				return err
			}
		}
		if transport == "tls" {
			tlsConn := tls.Client(conn, tlsConfig)
			if err := tlsConn.HandshakeContext(ctx); err != nil {
				return err
			}
			conn = tlsConn
		}
		if network == "tcp" {
			message = strconv.Itoa(len(message)) + " " + message
		}
		_, err = conn.Write([]byte(message))
		return err
	}, nil
}

func sslConfigPath(configDir, name string) (string, error) {
	if filepath.IsAbs(name) || filepath.Base(name) != name || name == "." || name == ".." {
		return "", fmt.Errorf("logging: TLS file must be a filename under config_dir/ssl")
	}
	dir := filepath.Join(configDir, "ssl")
	dirInfo, err := os.Lstat(dir)
	if err != nil {
		return "", fmt.Errorf("logging: inspect TLS directory: %w", err)
	}
	if !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("logging: TLS directory must be a real directory under config_dir")
	}
	path := filepath.Join(dir, name)
	fileInfo, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("logging: inspect TLS file: %w", err)
	}
	if !fileInfo.Mode().IsRegular() || fileInfo.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("logging: TLS file must be a regular file under config_dir/ssl")
	}
	return path, nil
}

func readSSLConfigFile(configDir, name string) ([]byte, error) {
	path, err := sslConfigPath(configDir, name)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func formatRFC5424(cfg SyslogConfig, event RemoteEvent) string {
	severity := 6
	switch event.Level {
	case "error", "err":
		severity = 3
	case "warn", "warning":
		severity = 4
	case "debug", "trace":
		severity = 7
	}
	app := cfg.AppName
	if app == "" {
		app = "airports"
	}
	app = strings.Map(func(r rune) rune {
		if r < 33 || r > 126 {
			return '_'
		}
		return r
	}, app)
	if len(app) > 48 {
		app = app[:48]
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "-"
	}
	host = strings.Map(func(r rune) rune {
		if r < 33 || r > 126 {
			return '_'
		}
		return r
	}, host)
	if len(host) > 255 {
		host = host[:255]
	}
	pri := cfg.Facility*8 + severity
	msg := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, event.Line)
	msgID := strings.ToUpper(event.Level)
	if msgID == "" {
		msgID = "-"
	}
	if len(msgID) > 32 {
		msgID = msgID[:32]
	}
	return fmt.Sprintf("<%d>1 %s %s %s %d %s - %s", pri, event.Time.UTC().Format(time.RFC3339Nano), host, app, os.Getpid(), msgID, msg)
}
