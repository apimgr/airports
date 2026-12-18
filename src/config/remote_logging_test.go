package config

import (
	"testing"

	"gopkg.in/yaml.v3"
)

func TestDefaultSyslogRemoteConfig(t *testing.T) {
	cfg := DefaultApplicationConfig()
	if cfg.Server.Logging.Syslog.Enabled {
		t.Fatal("remote syslog must be disabled by default")
	}
	if cfg.Server.Logging.Syslog.Transport != "udp" || cfg.Server.Logging.Syslog.Facility != 1 || !cfg.Server.Logging.Syslog.TLSVerifyPeer {
		t.Fatalf("unexpected syslog defaults: %#v", cfg.Server.Logging.Syslog)
	}
}

func TestSyslogConfigYAMLRoundTrip(t *testing.T) {
	input := []byte("server:\n  logs:\n    syslog:\n      enabled: true\n      forward_debug: true\n      address: collector.example:6514\n      transport: tls\n      facility: user\n      tls_verify_peer: true\n      tls_client_key_file: client.key\n")
	var cfg ApplicationConfig
	if err := yaml.Unmarshal(input, &cfg); err != nil {
		t.Fatal(err)
	}
	got := cfg.Server.Logging.Syslog
	if !got.Enabled || !got.ForwardDebug || got.Address != "collector.example:6514" || got.Transport != "tls" || got.Facility != 1 || got.TLSClientKeyFile != "client.key" {
		t.Fatalf("unexpected decoded syslog config: %#v", got)
	}
	encoded, err := yaml.Marshal(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	var roundTrip ApplicationConfig
	if err := yaml.Unmarshal(encoded, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if roundTrip.Server.Logging.Syslog != got {
		t.Fatalf("syslog config changed across YAML round trip: %#v", roundTrip.Server.Logging.Syslog)
	}
}
