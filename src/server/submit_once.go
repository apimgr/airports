package server

import (
	"bytes"
	"crypto/sha256"
	"io"
	"mime"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const submitOnceTTL = 10 * time.Minute

type submitOnceEntry struct {
	fingerprint [sha256.Size]byte
	done        chan struct{}
	expires     time.Time
	status      int
	header      http.Header
	body        []byte
}

type submitOnceStore struct {
	mu      sync.Mutex
	entries map[string]*submitOnceEntry
	now     func() time.Time
}

func newSubmitOnceStore() *submitOnceStore {
	return &submitOnceStore{entries: make(map[string]*submitOnceEntry), now: time.Now}
}

func (s *Server) submitOnceMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || isBackendAPIPath(r.URL.Path) || !isFormContentType(r.Header.Get("Content-Type")) {
			next.ServeHTTP(w, r)
			return
		}
		var parseErr error
		if mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mediaType == "multipart/form-data" {
			parseErr = r.ParseMultipartForm(32 << 20)
		} else {
			parseErr = r.ParseForm()
		}
		if parseErr != nil {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
			http.Error(w, "Invalid form submission", http.StatusBadRequest)
			return
		}
		ids := r.PostForm["submit_id"]
		if len(ids) != 1 {
			http.Error(w, "Invalid or missing submission identifier", http.StatusBadRequest)
			return
		}
		id := ids[0]
		if len(id) != 43 || strings.Trim(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-") != "" {
			http.Error(w, "Invalid or missing submission identifier", http.StatusBadRequest)
			return
		}
		fingerprint, err := submitFingerprint(r)
		if err != nil {
			http.Error(w, "Unable to validate form submission", http.StatusBadRequest)
			return
		}
		entry, first, conflict := s.submitOnceClaim(id, fingerprint)
		if conflict {
			http.Error(w, "Submission identifier was already used for another request", http.StatusConflict)
			return
		}
		if !first {
			select {
			case <-entry.done:
				replaySubmitResponse(w, entry)
			case <-r.Context().Done():
				http.Error(w, "Submission is still processing", http.StatusServiceUnavailable)
			}
			return
		}
		if r.MultipartForm != nil {
			defer func() { _ = r.MultipartForm.RemoveAll() }()
		}
		recorder := newSubmitResponseWriter()
		defer func() {
			if recovered := recover(); recovered != nil {
				entry.status = http.StatusInternalServerError
				entry.header = make(http.Header)
				entry.header.Set("Content-Type", "text/plain; charset=utf-8")
				entry.body = []byte("Internal Server Error\n")
				entry.expires = s.submitOnceNow().Add(submitOnceTTL)
				close(entry.done)
				panic(recovered)
			}
		}()
		next.ServeHTTP(recorder, r)
		if recorder.status == 0 {
			recorder.status = http.StatusOK
		}
		entry.status = recorder.status
		entry.header = recorder.header.Clone()
		entry.body = append([]byte(nil), recorder.body.Bytes()...)
		entry.expires = s.submitOnceNow().Add(submitOnceTTL)
		close(entry.done)
		replaySubmitResponse(w, entry)
	})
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

func isFormContentType(value string) bool {
	mediaType, _, err := mime.ParseMediaType(value)
	return err == nil && (mediaType == "application/x-www-form-urlencoded" || mediaType == "multipart/form-data")
}

func (s *Server) submitOnceClaim(id string, fingerprint [sha256.Size]byte) (*submitOnceEntry, bool, bool) {
	if s.submitOnce == nil {
		s.submitOnce = newSubmitOnceStore()
	}
	store := s.submitOnce
	store.mu.Lock()
	defer store.mu.Unlock()
	now := store.now()
	for key, entry := range store.entries {
		select {
		case <-entry.done:
			if !entry.expires.After(now) {
				delete(store.entries, key)
			}
		default:
		}
	}
	if entry, ok := store.entries[id]; ok {
		if entry.fingerprint != fingerprint {
			return nil, false, true
		}
		return entry, false, false
	}
	entry := &submitOnceEntry{fingerprint: fingerprint, done: make(chan struct{})}
	store.entries[id] = entry
	return entry, true, false
}

func (s *Server) submitOnceNow() time.Time {
	if s.submitOnce != nil && s.submitOnce.now != nil {
		return s.submitOnce.now()
	}
	return time.Now()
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

func replaySubmitResponse(w http.ResponseWriter, entry *submitOnceEntry) {
	for key := range w.Header() {
		w.Header().Del(key)
	}
	for key, values := range entry.header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(entry.status)
	_, _ = w.Write(entry.body)
}
