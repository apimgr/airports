package main

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestServerAddressCandidatesFollowSpecPriority(t *testing.T) {
	candidates := serverAddressCandidates("", false, "https://env.test", "domain.test", "80", "https://config.test", "https://official.test")
	var sources []string
	for _, candidate := range candidates {
		sources = append(sources, candidate.source)
	}
	want := []string{"AIRPORTS_SERVER_PRIMARY", "DOMAIN", "server.primary", "OfficialSite"}
	if !reflect.DeepEqual(sources, want) {
		t.Fatalf("candidate sources = %v, want %v", sources, want)
	}
	if got := candidates[1].value; got != "http://domain.test:80" {
		t.Errorf("DOMAIN candidate = %q, want http://domain.test:80", got)
	}
	if got := domainServerURL("https://domain.test/prefix", "8080"); got != "https://domain.test/prefix" {
		t.Errorf("full DOMAIN URL = %q, want its path preserved and PORT ignored", got)
	}
	if got := domainServerURL("2001:db8::1", "443"); got != "https://[2001:db8::1]:443" {
		t.Errorf("IPv6 DOMAIN URL = %q", got)
	}
}

func TestResolveServerAddressSkipsInvalidConfiguredDefault(t *testing.T) {
	candidates := []serverCandidate{
		{source: "server.primary", value: "https://wrong.test"},
		{source: "OfficialSite", value: "https://airports.test"},
	}
	var checked []string
	resolved, tried, err := resolveServerAddress(candidates, func(value string) error {
		checked = append(checked, value)
		if value == "https://wrong.test" {
			return http.ErrHandlerTimeout
		}
		return nil
	})
	if err != nil {
		t.Fatalf("resolveServerAddress() error = %v", err)
	}
	if resolved != "https://airports.test" || len(tried) != 1 || len(checked) != 2 {
		t.Fatalf("resolution = %q, tried %v, checked %v", resolved, tried, checked)
	}
}

func TestResolveServerAddressStopsOnInvalidExplicitSource(t *testing.T) {
	candidates := serverAddressCandidates("https://not-airports.test", true, "https://env.test", "", "", "https://config.test", "https://official.test")
	checked := 0
	resolved, tried, err := resolveServerAddress(candidates, func(string) error {
		checked++
		return http.ErrHandlerTimeout
	})
	if err == nil || resolved != "" || checked != 1 || len(tried) != 1 {
		t.Fatalf("explicit failure = %q, tried %v, checked %d, err %v", resolved, tried, checked, err)
	}
}

func TestCheckServerAutodiscoverRequiresThisProject(t *testing.T) {
	for _, test := range []struct {
		name    string
		body    string
		wantErr bool
	}{
		{name: "matching envelope", body: `{"ok":true,"data":{"name":"airports"}}`},
		{name: "wrong project", body: `{"ok":true,"data":{"name":"other"}}`, wantErr: true},
		{name: "missing envelope", body: `{"data":{"name":"airports"}}`, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/prefix/api/autodiscover" || r.Method != http.MethodGet {
					t.Errorf("autodiscover request = %s %s", r.Method, r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(test.body))
			}))
			t.Cleanup(server.Close)
			err := checkServerAutodiscover(server.URL + "/prefix/")
			if (err != nil) != test.wantErr {
				t.Fatalf("checkServerAutodiscover() error = %v, wantErr %v", err, test.wantErr)
			}
		})
	}
}
