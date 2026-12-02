package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Handler returns an http.Handler serving Toru's peer-to-peer JSON sync endpoints:
//   - POST /v1/sync: merges an incoming SyncBundle and responds with the local SyncBundle.
//   - GET  /v1/state: returns the local SyncBundle.
func (m *Manager) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/sync", m.handleSync)
	mux.HandleFunc("/v1/state", m.handleState)
	return mux
}

func (m *Manager) handleSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var incoming SyncBundle
	if err := json.NewDecoder(r.Body).Decode(&incoming); err != nil {
		http.Error(w, fmt.Sprintf("invalid sync bundle: %v", err), http.StatusBadRequest)
		return
	}

	if err := m.MergeBundle(incoming); err != nil {
		http.Error(w, fmt.Sprintf("merge failed: %v", err), http.StatusInternalServerError)
		return
	}

	bundle, err := m.ExportBundle()
	if err != nil {
		http.Error(w, fmt.Sprintf("export failed: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(bundle)
}

func (m *Manager) handleState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	bundle, err := m.ExportBundle()
	if err != nil {
		http.Error(w, fmt.Sprintf("export failed: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(bundle)
}

// SyncWithPeer performs a bidirectional JSON SyncBundle exchange with peerURL.
func (m *Manager) SyncWithPeer(ctx context.Context, peerURL string) error {
	bundle, err := m.ExportBundle()
	if err != nil {
		return err
	}

	payload, err := json.Marshal(bundle)
	if err != nil {
		return fmt.Errorf("marshal sync bundle: %w", err)
	}

	endpoint := strings.TrimRight(peerURL, "/") + "/v1/sync"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build request for %s: %w", peerURL, err)
	}
	req.Header.Set("Content-Type", "application/json")

	client := m.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("sync with %s: %w", peerURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("peer %s returned HTTP %d", peerURL, resp.StatusCode)
	}

	var remote SyncBundle
	if err := json.NewDecoder(resp.Body).Decode(&remote); err != nil {
		return fmt.Errorf("decode response from %s: %w", peerURL, err)
	}

	return m.MergeBundle(remote)
}

// SyncWithPeers exchanges state with every URL in peerURLs, collecting per-peer
// errors so unreachable peers do not block online ones.
func (m *Manager) SyncWithPeers(ctx context.Context, peerURLs []string) map[string]error {
	errs := make(map[string]error)
	for _, peer := range peerURLs {
		if peer == "" {
			continue
		}
		if err := m.SyncWithPeer(ctx, peer); err != nil {
			errs[peer] = err
		}
	}
	return errs
}

// ServeDaemon starts the peer HTTP server on listenAddr and, when unixSocketPath
// is non-empty, also serves on a local Unix domain socket. It blocks until ctx
// is canceled or a listener fails.
func (m *Manager) ServeDaemon(ctx context.Context, listenAddr, unixSocketPath string) error {
	handler := m.Handler()
	tcpSrv := &http.Server{
		Addr:              listenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 2)
	go func() {
		if err := tcpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("tcp listener %s: %w", listenAddr, err)
		}
	}()

	var unixSrv *http.Server
	if unixSocketPath != "" {
		if err := os.MkdirAll(filepath.Dir(unixSocketPath), 0755); err != nil {
			return fmt.Errorf("create unix socket dir: %w", err)
		}
		_ = os.Remove(unixSocketPath)
		ln, err := net.Listen("unix", unixSocketPath)
		if err != nil {
			_ = tcpSrv.Close()
			return fmt.Errorf("listen unix %s: %w", unixSocketPath, err)
		}
		unixSrv = &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 5 * time.Second,
		}
		go func() {
			if err := unixSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- fmt.Errorf("unix listener %s: %w", unixSocketPath, err)
			}
		}()
	}

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tcpSrv.Shutdown(shutdownCtx)
		if unixSrv != nil {
			_ = unixSrv.Shutdown(shutdownCtx)
			_ = os.Remove(unixSocketPath)
		}
		return nil
	case err := <-errCh:
		_ = tcpSrv.Close()
		if unixSrv != nil {
			_ = unixSrv.Close()
			_ = os.Remove(unixSocketPath)
		}
		return err
	}
}
