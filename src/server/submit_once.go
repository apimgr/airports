package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"mime"
	"net/http"
	"sort"
	"strings"
	"time"
)

const submitOnceTTL = 5 * time.Second

type submitOnceEntry struct {
	key     string
	done    chan struct{}
	expires time.Time
	status  int
	header  http.Header
	body    []byte
}

func (s *Server) submitOnceMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || isBackendAPIPath(r.URL.Path) || !isFormContentType(r.Header.Get("Content-Type")) {
			next.ServeHTTP(w, r)
			return
		}
		parseErr := parseSubmittedForm(r)
		if r.MultipartForm != nil {
			defer func() { _ = r.MultipartForm.RemoveAll() }()
		}
		if parseErr != nil {
			http.Error(w, "Invalid form submission", http.StatusBadRequest)
			return
		}
		fingerprint, err := submitFingerprint(r)
		if err != nil {
			http.Error(w, "Unable to validate form submission", http.StatusBadRequest)
			return
		}
		key := submitOnceKey(r, fingerprint)
		entry, first := s.submitOnceClaim(key)
		if !first {
			select {
			case <-entry.done:
				replaySubmitResponse(w, entry.status, entry.header, entry.body)
			case <-r.Context().Done():
				return
			}
			return
		}
		recorder := newSubmitResponseWriter()
		defer func() {
			if recovered := recover(); recovered != nil {
				recorder.status = http.StatusInternalServerError
				recorder.header = make(http.Header)
				recorder.header.Set("Content-Type", "text/plain; charset=utf-8")
				recorder.body.Reset()
				recorder.body.WriteString("Internal Server Error\n")
				s.submitOnceComplete(entry, recorder)
				panic(recovered)
			}
		}()
		next.ServeHTTP(recorder, r)
		s.submitOnceComplete(entry, recorder)
		replaySubmitResponse(w, entry.status, entry.header, entry.body)
	})
}

func parseSubmittedForm(r *http.Request) error {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType == "multipart/form-data" {
		return r.ParseMultipartForm(32 << 20)
	}
	return r.ParseForm()
}

func isFormContentType(value string) bool {
	mediaType, _, err := mime.ParseMediaType(value)
	return err == nil && (mediaType == "application/x-www-form-urlencoded" || mediaType == "multipart/form-data")
}

func submitFingerprint(r *http.Request) ([sha256.Size]byte, error) {
	hash := sha256.New()
	_, _ = io.WriteString(hash, r.Method+"\x00"+r.URL.RequestURI()+"\x00"+r.PostForm.Encode())
	if r.MultipartForm != nil {
		keys := make([]string, 0, len(r.MultipartForm.File))
		for key := range r.MultipartForm.File {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			for _, header := range r.MultipartForm.File[key] {
				_, _ = io.WriteString(hash, "\x00"+key+"\x00"+header.Filename+"\x00")
				file, err := header.Open()
				if err != nil {
					return [sha256.Size]byte{}, err
				}
				if _, err := io.Copy(hash, file); err != nil {
					_ = file.Close()
					return [sha256.Size]byte{}, err
				}
				if err := file.Close(); err != nil {
					return [sha256.Size]byte{}, err
				}
			}
		}
	}
	var fingerprint [sha256.Size]byte
	copy(fingerprint[:], hash.Sum(nil))
	return fingerprint, nil
}

func submitOnceKey(r *http.Request, fingerprint [sha256.Size]byte) string {
	identity := ""
	for _, cookie := range r.Cookies() {
		name := strings.ToLower(cookie.Name)
		if cookie.Value != "" && (strings.Contains(name, "session") || strings.Contains(name, "owner")) {
			identity = cookie.Name + "=" + cookie.Value
			break
		}
	}
	if identity == "" {
		identity = getClientIP(r)
	}
	sum := sha256.Sum256([]byte(identity + "\x00" + r.Method + "\x00" + r.URL.Path + "\x00" + hex.EncodeToString(fingerprint[:])))
	return hex.EncodeToString(sum[:])
}

func (s *Server) submitOnceClaim(key string) (*submitOnceEntry, bool) {
	s.submitOnceMu.Lock()
	defer s.submitOnceMu.Unlock()
	if s.submitOnce == nil {
		s.submitOnce = make(map[string]*submitOnceEntry)
	}
	now := time.Now()
	for existingKey, existing := range s.submitOnce {
		if !existing.expires.IsZero() && !now.Before(existing.expires) {
			delete(s.submitOnce, existingKey)
		}
	}
	if entry := s.submitOnce[key]; entry != nil {
		return entry, false
	}
	entry := &submitOnceEntry{key: key, done: make(chan struct{})}
	s.submitOnce[key] = entry
	return entry, true
}

func (s *Server) submitOnceComplete(entry *submitOnceEntry, recorder *submitResponseWriter) {
	s.submitOnceMu.Lock()
	defer s.submitOnceMu.Unlock()
	if recorder.status == 0 {
		recorder.status = http.StatusOK
	}
	entry.status = recorder.status
	entry.header = recorder.header.Clone()
	entry.body = append([]byte(nil), recorder.body.Bytes()...)
	entry.expires = time.Now().Add(submitOnceTTL)
	close(entry.done)
	time.AfterFunc(submitOnceTTL, func() {
		s.submitOnceMu.Lock()
		defer s.submitOnceMu.Unlock()
		if s.submitOnce[entry.key] == entry {
			delete(s.submitOnce, entry.key)
		}
	})
}

type submitResponseWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newSubmitResponseWriter() *submitResponseWriter {
	return &submitResponseWriter{header: make(http.Header)}
}

func (w *submitResponseWriter) Header() http.Header { return w.header }

func (w *submitResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *submitResponseWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(data)
}

func replaySubmitResponse(w http.ResponseWriter, status int, headers http.Header, body []byte) {
	for key, values := range headers {
		w.Header().Del(key)
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
