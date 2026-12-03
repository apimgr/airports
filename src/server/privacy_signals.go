package server

import (
	"bufio"
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"strings"

	"github.com/apimgr/airports/src/logging"
)

type privacySignalContextKey struct{}

type privacySignal struct {
	optOut bool
	source string
}

func privacyOptOut(r *http.Request) bool {
	if r == nil {
		return false
	}
	value, _ := r.Context().Value(privacySignalContextKey{}).(privacySignal)
	return value.optOut
}

// gpcSignalReceived reports whether this request carried an honored GPC signal.
func gpcSignalReceived(r *http.Request) bool {
	if r == nil {
		return false
	}
	signal, _ := r.Context().Value(privacySignalContextKey{}).(privacySignal)
	return signal.source == "gpc"
}

func privacySignalNotice(r *http.Request) string {
	if r != nil {
		signal, _ := r.Context().Value(privacySignalContextKey{}).(privacySignal)
		if signal.optOut {
			if signal.source == "dnt" {
				return "DNT: 1 received; non-essential cookies and analytics are disabled for this request."
			}
			return "Sec-GPC: 1 received; non-essential cookies and analytics are disabled for this request."
		}
	}
	return ""
}

func (s *Server) privacySignalMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gpc := strings.TrimSpace(r.Header.Get("Sec-GPC")) == "1"
		dnt := false
		if !gpc && s != nil && s.config != nil && s.config.Web.Headers.HonorDNT {
			dnt = strings.TrimSpace(r.Header.Get("DNT")) == "1"
		}
		signal := privacySignal{optOut: gpc || dnt}
		if gpc {
			signal.source = "gpc"
		} else if dnt {
			signal.source = "dnt"
		}
		ctx := context.WithValue(r.Context(), privacySignalContextKey{}, signal)
		if signal.optOut {
			if s != nil && s.auditLogger != nil {
				event := "event=compliance.gpc_honored signal=" + signal.source
				if err := s.auditLogger.WriteAudit(logging.AuditCategoryServer, event); err != nil {
					log.Printf("privacy signal audit write failed for compliance.gpc_honored: %v", err)
				}
			}
			r = r.WithContext(ctx)
			required := s.requiredPrivacyCookies()
			r = withoutNonessentialCookies(r, required)
			w = &privacyCookieResponseWriter{ResponseWriter: w, required: required}
		} else {
			r = r.WithContext(ctx)
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requiredPrivacyCookies() map[string]bool {
	name := "csrf_token"
	if s != nil && s.config != nil && s.config.Server.CSRF.CookieName != "" {
		name = s.config.Server.CSRF.CookieName
	}
	return map[string]bool{
		name: true, consentCookieName: true, ccpaOptOutCookieName: true,
		ownerTokenCookieName: true, ownerTokenLegacyCookieName: true,
	}
}

func withoutNonessentialCookies(r *http.Request, required map[string]bool) *http.Request {
	if r == nil || len(r.Cookies()) == 0 {
		return r
	}
	var cookies []string
	for _, cookie := range r.Cookies() {
		if required[cookie.Name] {
			cookies = append(cookies, cookie.Name+"="+cookie.Value)
		}
	}
	clone := r.Clone(r.Context())
	clone.Header = r.Header.Clone()
	clone.Header.Del("Cookie")
	if len(cookies) > 0 {
		clone.Header.Set("Cookie", strings.Join(cookies, "; "))
	}
	return clone
}

type privacyCookieResponseWriter struct {
	http.ResponseWriter
	required map[string]bool
	wrote    bool
}

func (w *privacyCookieResponseWriter) filterCookies() {
	values := w.Header().Values("Set-Cookie")
	w.Header().Del("Set-Cookie")
	for _, value := range values {
		name, _, ok := strings.Cut(value, "=")
		if ok && w.required[strings.TrimSpace(name)] {
			w.Header().Add("Set-Cookie", value)
		}
	}
}

func (w *privacyCookieResponseWriter) WriteHeader(code int) {
	if !w.wrote {
		w.filterCookies()
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *privacyCookieResponseWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		w.filterCookies()
		w.wrote = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *privacyCookieResponseWriter) Flush() {
	if !w.wrote {
		w.filterCookies()
		w.wrote = true
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *privacyCookieResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	return hijacker.Hijack()
}

func (w *privacyCookieResponseWriter) Push(target string, options *http.PushOptions) error {
	if pusher, ok := w.ResponseWriter.(http.Pusher); ok {
		return pusher.Push(target, options)
	}
	return http.ErrNotSupported
}

func (w *privacyCookieResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *privacyCookieResponseWriter) ReadFrom(r io.Reader) (int64, error) {
	if !w.wrote {
		w.filterCookies()
		w.wrote = true
	}
	if readerFrom, ok := w.ResponseWriter.(io.ReaderFrom); ok {
		return readerFrom.ReadFrom(r)
	}
	return io.Copy(w.ResponseWriter, r)
}

func (s *Server) secFetchValidationMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isBackendAPIPath(r.URL.Path) || compatibilityRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		var exemptions []string
		if s != nil && s.config != nil {
			exemptions = s.config.Server.CSRF.ExemptPaths
		}
		if mutatingMethod(r.Method) && strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") &&
			!isBearerRequest(r) && !csrfPathExempt(r.URL.Path, exemptions) {
			writeJSONError(w, r, http.StatusForbidden, "CROSS_SITE_REQUEST", "cross-site state-changing request rejected")
			return
		}
		if r.Header.Get("Sec-Fetch-Dest") == "iframe" && r.Header.Get("Sec-Fetch-Site") != "" &&
			r.Header.Get("Sec-Fetch-Site") != "same-origin" {
			writeJSONError(w, r, http.StatusForbidden, "FRAME_REQUEST_REJECTED", "framed request rejected")
			return
		}
		if r.Header.Get("Sec-Fetch-User") == "?0" && sensitiveOperatorTokenFlow(r) {
			writeJSONError(w, r, http.StatusForbidden, "USER_GESTURE_REQUIRED", "user-initiated navigation required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func mutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func compatibilityRequest(r *http.Request) bool {
	path := strings.ToLower(r.URL.Path)
	return strings.HasSuffix(path, ".txt") || strings.HasSuffix(path, ".jsonl") || strings.HasSuffix(path, ".xml")
}

func sensitiveOperatorTokenFlow(r *http.Request) bool {
	path := strings.ToLower(r.URL.Path)
	return strings.Contains(path, "/server/tokens") || strings.Contains(path, "/server/security/") || strings.HasPrefix(path, "/debug/")
}
