package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTestChallenge(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/api/v1/challenge" {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"nonce": strings.Repeat("a", 64)})
	return true
}

func testServerFingerprint(server *httptest.Server) string {
	if server != nil && server.TLS != nil && len(server.TLS.Certificates) > 0 && len(server.TLS.Certificates[0].Certificate) > 0 {
		sum := sha256.Sum256(server.TLS.Certificates[0].Certificate[0])
		return hex.EncodeToString(sum[:])
	}
	return ""
}

// passwordProofValid reports whether r carries a valid X-M3TAL-Password-Proof
// for the given password and peer fingerprint, mirroring the real
// m3tal-mesh-node verification.
func passwordProofValid(r *http.Request, password, fp string) bool {
	proof := r.Header.Get("X-M3TAL-Password-Proof")
	if proof == "" {
		return false
	}
	nonce := r.Header.Get("X-M3TAL-Nonce")
	clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
	expected := passwordRequestProof(password, nonce, clientNonce, fp)
	return hmac.Equal([]byte(expected), []byte(proof))
}

// setPasswordAuthProof emits the X-M3TAL-Password-Auth-Proof response header a
// real mesh-node sends after password-proof authentication. body must be the
// exact response body about to be written.
func setPasswordAuthProof(w http.ResponseWriter, r *http.Request, password, fp string, body []byte) {
	nonce := r.Header.Get("X-M3TAL-Nonce")
	clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
	w.Header().Set("X-M3TAL-Password-Auth-Proof", passwordResponseProof(password, nonce, clientNonce, body, fp))
}

func testTLSCert(t *testing.T, commonName string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	template := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func TestFetchRemoteVerifiesAndReadsTelemetry(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		nonce := r.Header.Get("X-M3TAL-Nonce")
		clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
		fp := testServerFingerprint(server)
		if r.Header.Get("X-M3TAL-Proof") != requestProof("shared-secret", nonce, clientNonce, fp) {
			http.Error(w, "invalid pairing token", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		body, _ := json.Marshal(remoteResponse{
			Name: "mesh-server", Hostname: "mesh-server",
			Telemetry: remoteTelemetry{Hostname: "mesh-server", Cores: 8, Load1m: 2, RAMTotalGB: 32, StorageTotalGB: 1000},
		})
		w.Header().Set("X-M3TAL-Proof", responseProof("shared-secret", nonce, clientNonce, body, fp))
		_, _ = w.Write(body)
	}))
	defer server.Close()

	node, err := fetchRemote(server.Listener.Addr().String(), "shared-secret", 9321)
	if err != nil {
		t.Fatalf("fetchRemote returned error: %v", err)
	}
	if node.Name != "mesh-server" || node.Cores != 8 || node.Status != "online" {
		t.Fatalf("unexpected remote node: %+v", node)
	}
	if node.Fingerprint != testServerFingerprint(server) {
		t.Fatalf("expected node fingerprint %s, got %s", testServerFingerprint(server), node.Fingerprint)
	}
}

func TestFetchRemoteRejectsUnauthenticatedTelemetry(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		_, _ = io.WriteString(w, `{"hostname":"spoofed","telemetry":{"cores":4}}`)
	}))
	defer server.Close()
	if _, err := fetchRemote(server.Listener.Addr().String(), "shared-secret", 9321); err == nil {
		t.Fatal("expected unauthenticated telemetry response to be rejected")
	}
}

func TestFetchRemoteRejectsWrongTokenAndIncompatiblePeer(t *testing.T) {
	unauthorized := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		http.Error(w, "invalid pairing token", http.StatusUnauthorized)
	}))
	defer unauthorized.Close()
	if _, err := fetchRemote(unauthorized.Listener.Addr().String(), "bad", 9321); err == nil || err.Error() != "pairing token was rejected by "+unauthorized.Listener.Addr().String() {
		t.Fatalf("expected token rejection, got %v", err)
	}

	incompatible := httptest.NewTLSServer(http.NotFoundHandler())
	defer incompatible.Close()
	if _, err := fetchRemote(incompatible.Listener.Addr().String(), "secret", 9321); err == nil {
		t.Fatal("expected incompatible peer to be rejected")
	}
}

func TestFetchRemoteRejectsEmptyTokenWhenRequired(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	// Default config requires pairing token
	if _, err := fetchRemote("127.0.0.1:9321", "", 9321); err == nil {
		t.Fatal("expected fetchRemote to reject empty token when required")
	}
}

func TestRefreshRemotePeersAuthenticationRequiredWhenTokenMissing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	defaultTrue := true
	if err := saveMeshConfig(meshConfig{PairingToken: "", RequirePairingToken: &defaultTrue, ListenPort: 9321}); err != nil {
		t.Fatal(err)
	}
	remoteNodes = []MeshNode{{ID: "node-test", Name: "Node Test", IP: "127.0.0.1:9321", Status: "online"}}
	refreshRemotePeers()
	peers := snapshotPeers()
	if len(peers) != 1 || peers[0].Status != "offline" || peers[0].LastSeen != "authentication required" {
		t.Fatalf("expected node to be marked offline with 'authentication required', got: %+v", peers)
	}
}

func TestPeerPersistenceAcrossRestart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	peers := []MeshNode{{ID: "node-one", Name: "server", IP: "192.0.2.10:9321", Status: "online"}}
	if err := savePeers(peers); err != nil {
		t.Fatalf("savePeers returned error: %v", err)
	}
	reloaded := loadPeers()
	if len(reloaded) != 1 || reloaded[0].ID != peers[0].ID || reloaded[0].IP != peers[0].IP {
		t.Fatalf("peer state did not persist: %+v", reloaded)
	}
	info, err := os.Stat(peersPath())
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("peer store permissions = %o, want 600", info.Mode().Perm())
	}
}

func TestFailedPairDoesNotAddOrPersistPeer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	remoteNodes = []MeshNode{}
	if _, err := pairAndPersistPeer("127.0.0.1:1", "unreachable", "server", "secret", ""); err == nil {
		t.Fatal("expected unreachable node to fail pairing")
	}
	if peers := snapshotPeers(); len(peers) != 0 {
		t.Fatalf("failed pairing added a peer: %+v", peers)
	}
	if _, err := os.Stat(peersPath()); !os.IsNotExist(err) {
		t.Fatalf("failed pairing should not create peer state, stat error = %v", err)
	}
}

func TestPairingDoesNotReplaceSharedToken(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := saveMeshConfig(meshConfig{PairingToken: "first-token", ListenPort: 9321}); err != nil {
		t.Fatal(err)
	}
	if _, err := pairAndPersistPeer("127.0.0.1:1", "node", "server", "second-token", ""); err == nil {
		t.Fatal("expected a conflicting shared token to be rejected")
	}
	if got := loadMeshConfig().PairingToken; got != "first-token" {
		t.Fatalf("pairing changed the configured token to %q", got)
	}
}

func TestPeerMemoryChangesOnlyAfterPersistence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	remoteNodes = []MeshNode{{ID: "existing", IP: "192.0.2.1:9321"}}
	path := peersPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := persistPeerUpsert(MeshNode{ID: "new", IP: "192.0.2.2:9321"}, false, false); err == nil {
		t.Fatal("expected peer persistence to fail")
	}
	if got := snapshotPeers(); len(got) != 1 || got[0].ID != "existing" {
		t.Fatalf("failed save mutated in-memory fleet: %+v", got)
	}
	if found, err := persistPeerRemoval("existing"); err == nil || found {
		t.Fatalf("expected failed removal save, got found=%v err=%v", found, err)
	}
	if got := snapshotPeers(); len(got) != 1 || got[0].ID != "existing" {
		t.Fatalf("failed removal mutated in-memory fleet: %+v", got)
	}
}

func TestRefreshPreservesMetadataFromConcurrentRepair(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := saveMeshConfig(meshConfig{PairingToken: "refresh-token", ListenPort: 9321}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		nonce := r.Header.Get("X-M3TAL-Nonce")
		clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
		fp := testServerFingerprint(server)
		if r.Header.Get("X-M3TAL-Proof") != requestProof("refresh-token", nonce, clientNonce, fp) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		close(started)
		<-release
		body, _ := json.Marshal(remoteResponse{Hostname: "refresh-test", Telemetry: remoteTelemetry{Hostname: "refresh-test", Cores: 2}})
		w.Header().Set("X-M3TAL-Proof", responseProof("refresh-token", nonce, clientNonce, body, fp))
		_, _ = w.Write(body)
	}))
	defer server.Close()

	remoteNodes = []MeshNode{{ID: "node-refresh", Name: "Old name", Role: "server", IP: server.Listener.Addr().String(), Fingerprint: testServerFingerprint(server)}}
	done := make(chan struct{})
	go func() {
		refreshRemotePeers()
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("refresh did not reach the peer")
	}
	repaired := snapshotPeers()[0]
	repaired.Name, repaired.Role = "Updated name", "workstation"
	if err := persistPeerUpsert(repaired, false, false); err != nil {
		t.Fatal(err)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("refresh did not finish")
	}
	peers := snapshotPeers()
	if len(peers) != 1 || peers[0].Name != "Updated name" || peers[0].Role != "workstation" {
		t.Fatalf("refresh overwrote repaired metadata: %+v", peers)
	}
}

func TestFetchRemoteRejectsReplayedResponseProof(t *testing.T) {
	capturedBody, _ := json.Marshal(remoteResponse{Hostname: "mesh-server", Telemetry: remoteTelemetry{Hostname: "mesh-server", Cores: 4}})
	capturedProof := responseProof("shared-secret", strings.Repeat("a", 64), strings.Repeat("b", 64), capturedBody)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-M3TAL-Proof", capturedProof)
		_, _ = w.Write(capturedBody)
	}))
	defer server.Close()
	if _, err := fetchRemote(server.Listener.Addr().String(), "shared-secret", 9321); err == nil {
		t.Fatal("expected a replayed response proof to be rejected")
	}
}

func TestDiscoveryConcurrentVerification(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := saveMeshConfig(meshConfig{PairingToken: "discovery-token", ListenPort: 9321}); err != nil {
		t.Fatal(err)
	}
	slowServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		time.Sleep(5 * time.Second)
		http.Error(w, "too slow", http.StatusRequestTimeout)
	}))
	defer slowServer.Close()
	var fastServer *httptest.Server
	fastServer = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		nonce := r.Header.Get("X-M3TAL-Nonce")
		clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
		fp := testServerFingerprint(fastServer)
		if r.Header.Get("X-M3TAL-Proof") != requestProof("discovery-token", nonce, clientNonce, fp) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, _ := json.Marshal(remoteResponse{Hostname: "fast-node", Telemetry: remoteTelemetry{Hostname: "fast-node", Cores: 4}})
		w.Header().Set("X-M3TAL-Proof", responseProof("discovery-token", nonce, clientNonce, body, fp))
		_, _ = w.Write(body)
	}))
	defer fastServer.Close()

	candidates := []string{slowServer.Listener.Addr().String(), fastServer.Listener.Addr().String()}
	start := time.Now()
	discovered := verifyCandidates(candidates, nil, []string{"discovery-token"}, 9321)
	elapsed := time.Since(start)
	if len(discovered) != 1 || discovered[0].Name != "fast-node" {
		t.Fatalf("concurrent verification failed to find fast node: %+v", discovered)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("concurrent verification took too long: %v (expected < 5s)", elapsed)
	}
}

func TestFetchRemoteRejectsRelayedChallengeToDifferentServer(t *testing.T) {
	var legitServer *httptest.Server
	legitServer = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		nonce := r.Header.Get("X-M3TAL-Nonce")
		clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
		fp := testServerFingerprint(legitServer)
		if r.Header.Get("X-M3TAL-Proof") != requestProof("shared-secret", nonce, clientNonce, fp) {
			http.Error(w, "invalid pairing token", http.StatusUnauthorized)
			return
		}
		body, _ := json.Marshal(remoteResponse{Hostname: "legit", Telemetry: remoteTelemetry{Hostname: "legit", Cores: 4}})
		w.Header().Set("X-M3TAL-Proof", responseProof("shared-secret", nonce, clientNonce, body, fp))
		_, _ = w.Write(body)
	}))
	legitCert := testTLSCert(t, "legit-server")
	legitServer.TLS = &tls.Config{Certificates: []tls.Certificate{legitCert}}
	legitServer.StartTLS()
	defer legitServer.Close()

	attackerServer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/challenge" {
			resp, err := legitServer.Client().Post(legitServer.URL+"/api/v1/challenge", "application/json", nil)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			defer resp.Body.Close()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.Copy(w, resp.Body)
			return
		}
		relayedReq, _ := http.NewRequest(http.MethodGet, legitServer.URL+"/api/v1/telemetry", nil)
		relayedReq.Header.Set("X-M3TAL-Nonce", r.Header.Get("X-M3TAL-Nonce"))
		relayedReq.Header.Set("X-M3TAL-Client-Nonce", r.Header.Get("X-M3TAL-Client-Nonce"))
		relayedReq.Header.Set("X-M3TAL-Proof", r.Header.Get("X-M3TAL-Proof"))
		resp, err := legitServer.Client().Do(relayedReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer resp.Body.Close()
		for k, vv := range resp.Header {
			for _, v := range vv {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	attackerCert := testTLSCert(t, "attacker-server")
	attackerServer.TLS = &tls.Config{Certificates: []tls.Certificate{attackerCert}}
	attackerServer.StartTLS()
	defer attackerServer.Close()

	_, err := fetchRemote(attackerServer.Listener.Addr().String(), "shared-secret", 9321)
	if err == nil {
		t.Fatal("expected relayed challenge to different TLS server to be rejected")
	}
}

func TestFetchRemoteRESTTokenAndOptionalPassword(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	nodeMutex.Lock()
	remoteNodes = []MeshNode{}
	nodeMutex.Unlock()

	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			nonce := r.Header.Get("X-M3TAL-Nonce")
			clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
			fp := testServerFingerprint(server)
			// Must receive HMAC proofs (not raw token or password)
			if r.Header.Get("X-M3TAL-Proof") != requestProof("node-api-token", nonce, clientNonce, fp) ||
				!passwordProofValid(r, "node-pass", fp) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			body, _ := json.Marshal(remoteResponse{
				Name: "auth-server", Hostname: "auth-server",
				Telemetry: remoteTelemetry{Hostname: "auth-server", Cores: 16, RAMTotalGB: 64, StorageTotalGB: 2000},
			})
			w.Header().Set("X-M3TAL-Proof", responseProof("node-api-token", nonce, clientNonce, body, fp))
			setPasswordAuthProof(w, r, "node-pass", fp, body)
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	// 1. Valid token and password via HMAC
	node, err := fetchRemoteWithAuth(server.Listener.Addr().String(), "node-api-token", "node-pass", 9321, testServerFingerprint(server))
	if err != nil {
		t.Fatalf("fetchRemoteWithAuth failed: %v", err)
	}
	if node.Name != "auth-server" || node.Cores != 16 || node.Password == "" || node.APIToken == "" {
		t.Fatalf("unexpected node payload: %+v", node)
	}
	// Verify JSON marshaling does NOT expose token or password
	nodeJSON, _ := json.Marshal(node)
	if strings.Contains(string(nodeJSON), "node-api-token") || strings.Contains(string(nodeJSON), "node-pass") {
		t.Fatalf("MeshNode JSON serialization leaked secrets: %s", nodeJSON)
	}

	// 2. Wrong password -> error
	_, err = fetchRemoteWithAuth(server.Listener.Addr().String(), "node-api-token", "wrong-pass", 9321, testServerFingerprint(server))
	if err == nil {
		t.Fatal("expected failure with wrong password")
	}

	// 3. Challenge failure must fail closed (not fallback to insecure request)
	badChallengeServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/challenge" {
			http.Error(w, "challenge failed", http.StatusInternalServerError)
			return
		}
		http.Error(w, "should not be reached", http.StatusOK)
	}))
	defer badChallengeServer.Close()
	_, err = fetchRemoteWithAuth(badChallengeServer.Listener.Addr().String(), "node-api-token", "node-pass", 9321, testServerFingerprint(badChallengeServer))
	if err == nil {
		t.Fatal("expected fetchRemoteWithAuth to fail closed when challenge fails")
	}

	// 4. Password-only peer (token == "", password != "")
	var passOnlyServer *httptest.Server
	passOnlyServer = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/challenge" {
			n, _ := newMeshNonce()
			_ = json.NewEncoder(w).Encode(map[string]string{"nonce": n})
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			fp := testServerFingerprint(passOnlyServer)
			if !passwordProofValid(r, "only-pass", fp) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			body, _ := json.Marshal(remoteResponse{
				Name: "pass-only-server", Hostname: "pass-only-server",
				Telemetry: remoteTelemetry{Hostname: "pass-only-server", Cores: 4, RAMTotalGB: 16, StorageTotalGB: 500},
			})
			setPasswordAuthProof(w, r, "only-pass", fp, body)
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer passOnlyServer.Close()

	// Unpinned password proof must be refused before any request is sent.
	if _, err := fetchRemoteWithAuth(passOnlyServer.Listener.Addr().String(), "", "only-pass", 9321); !errors.Is(err, ErrPasswordPinRequired) {
		t.Fatalf("expected ErrPasswordPinRequired for unpinned password peer, got %v", err)
	}
	passNode, err := fetchRemoteWithAuth(passOnlyServer.Listener.Addr().String(), "", "only-pass", 9321, testServerFingerprint(passOnlyServer))
	if err != nil {
		t.Fatalf("fetchRemoteWithAuth on password-only server failed: %v", err)
	}
	if passNode.Name != "pass-only-server" || passNode.Password == "" || passNode.APIToken != "" {
		t.Fatalf("unexpected password-only node: %+v", passNode)
	}

	// 5. Pair and persist
	paired, err := pairAndPersistPeer(server.Listener.Addr().String(), "Auth Box", "nas", "node-api-token", "node-pass")
	if err != nil {
		t.Fatalf("pairAndPersistPeer failed: %v", err)
	}
	if paired.Name != "Auth Box" || paired.Role != "nas" || paired.Password == "" {
		t.Fatalf("unexpected paired node: %+v", paired)
	}

	// 6. Verify peers persistence
	peers := loadPeers()
	if len(peers) != 1 || peers[0].Password != "node-pass" || peers[0].APIToken != "node-api-token" {
		t.Fatalf("expected persisted peer with credentials, got: %+v", peers)
	}
}

func TestPairingWithBlankCredentialsInheritsDefaultsAndFollowsRotatedToken(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	remoteNodes = []MeshNode{}

	currentSharedToken := "initial-token"
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			nonce := r.Header.Get("X-M3TAL-Nonce")
			clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
			fp := testServerFingerprint(server)
			if r.Header.Get("X-M3TAL-Proof") != requestProof(currentSharedToken, nonce, clientNonce, fp) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			body, _ := json.Marshal(remoteResponse{
				Name: "default-peer", Hostname: "default-peer",
				Telemetry: remoteTelemetry{Hostname: "default-peer", Cores: 4, RAMTotalGB: 16, StorageTotalGB: 200},
			})
			w.Header().Set("X-M3TAL-Proof", responseProof(currentSharedToken, nonce, clientNonce, body, fp))
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	if err := saveMeshConfig(meshConfig{PairingToken: "initial-token", ListenPort: 9321}); err != nil {
		t.Fatal(err)
	}

	// Pair with blank credentials
	addr := server.Listener.Addr().String()
	paired, err := pairAndPersistPeer(addr, "Default Peer", "worker", "", "")
	if err != nil {
		t.Fatalf("pairAndPersistPeer failed: %v", err)
	}
	if paired.APIToken != "" || paired.Password != "" {
		t.Fatalf("expected empty credential overrides on peer, got: %+v", paired)
	}

	// Rotate shared token on both mesh config and server
	currentSharedToken = "rotated-token"
	if err := saveMeshConfig(meshConfig{PairingToken: "rotated-token", ListenPort: 9321}); err != nil {
		t.Fatal(err)
	}

	// Refresh remote peers - should use the rotated default token
	refreshRemotePeers()
	peers := snapshotPeers()
	if len(peers) != 1 || peers[0].Status != "online" {
		t.Fatalf("expected peer to refresh successfully with rotated token, got: %+v", peers)
	}
}

func TestDiscoveryVerifyCandidatesUsesPairingTokenAndNeverSendsPassword(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	remoteNodes = []MeshNode{}

	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			if r.Header.Get("X-M3TAL-Password") != "" || r.Header.Get("X-M3TAL-Password-Proof") != "" {
				http.Error(w, "password must not be sent during discovery", http.StatusBadRequest)
				return
			}
			nonce := r.Header.Get("X-M3TAL-Nonce")
			clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
			fp := testServerFingerprint(server)
			if r.Header.Get("X-M3TAL-Proof") != requestProof("discovery-secret-tok", nonce, clientNonce, fp) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			body, _ := json.Marshal(remoteResponse{
				Name: "discovered-box", Hostname: "discovered-box",
				Telemetry: remoteTelemetry{Hostname: "discovered-box", Cores: 8, RAMTotalGB: 32, StorageTotalGB: 1000},
			})
			w.Header().Set("X-M3TAL-Proof", responseProof("discovery-secret-tok", nonce, clientNonce, body, fp))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	addr := server.Listener.Addr().String()
	discovered := verifyCandidates([]string{addr}, nil, []string{"discovery-secret-tok"}, 9321)
	if len(discovered) != 1 || discovered[0].Name != "discovered-box" {
		t.Fatalf("expected candidate to be verified using pairing token HMAC proof, got: %+v", discovered)
	}
}

func TestRePairingExistingIPUpdatesAndReplacesPeer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	remoteNodes = []MeshNode{}

	// 1. Initial peer
	p1 := MeshNode{ID: "node-old-id", Name: "Old Hostname", IP: "192.168.1.100:9321", APIToken: "tok-1"}
	if err := persistPeerUpsert(p1, false, false); err != nil {
		t.Fatalf("persistPeerUpsert failed: %v", err)
	}

	// 2. Re-pairing same IP with new ID (hostname change) replaces the entry
	p1Renamed := MeshNode{ID: "node-new-id", Name: "Renamed Hostname", IP: "192.168.1.100:9321", APIToken: "tok-2"}
	if err := persistPeerUpsert(p1Renamed, false, false); err != nil {
		t.Fatalf("re-pairing with new ID failed: %v", err)
	}
	peers := snapshotPeers()
	if len(peers) != 1 || peers[0].ID != "node-new-id" || peers[0].Name != "Renamed Hostname" || peers[0].APIToken != "tok-2" {
		t.Fatalf("expected re-pairing to replace existing entry, got: %+v", peers)
	}

	// 3. Second peer
	p2 := MeshNode{ID: "node-2", Name: "Second Host", IP: "192.168.1.200:9321"}
	if err := persistPeerUpsert(p2, false, false); err != nil {
		t.Fatalf("persistPeerUpsert for second peer failed: %v", err)
	}

	// 4. Updating second peer to use first peer's IP must fail with duplicate IP error
	p2Conflicting := MeshNode{ID: "node-2", Name: "Second Host", IP: "192.168.1.100:9321"}
	if err := persistPeerUpsert(p2Conflicting, false, false); err == nil {
		t.Fatal("expected duplicate IP error when existing peer changes IP to another peer's IP")
	}

	// Verify fleet remains clean with 2 peers
	finalPeers := snapshotPeers()
	if len(finalPeers) != 2 || finalPeers[0].ID != "node-new-id" || finalPeers[1].ID != "node-2" {
		t.Fatalf("fleet corrupted after rejected duplicate IP: %+v", finalPeers)
	}
}

func TestFetchRemoteRejectsHandshakeFingerprintMismatch(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/challenge" {
			_ = json.NewEncoder(w).Encode(map[string]string{"nonce": "validnonce1234567890"})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	addr := server.Listener.Addr().String()
	_, err := fetchRemoteWithAuth(addr, "test-token", "", 9321, "0000000000000000000000000000000000000000000000000000000000000000")
	if err == nil {
		t.Fatal("expected handshake rejection on mismatched fingerprint, got success")
	}
	if !strings.Contains(err.Error(), "certificate fingerprint mismatch") {
		t.Fatalf("expected fingerprint mismatch error, got: %v", err)
	}
}

func TestRePairingExistingIPClearsCredentialOverridesWhenEmpty(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	remoteNodes = []MeshNode{}

	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fp := testServerFingerprint(server)
		if r.URL.Path == "/api/v1/challenge" {
			w.Header().Set("Content-Type", "application/json")
			nonce, _ := newMeshNonce()
			_ = json.NewEncoder(w).Encode(map[string]string{"nonce": nonce})
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			body, _ := json.Marshal(remoteResponse{
				Hostname:  "test-repaired-node",
				Telemetry: remoteTelemetry{Hostname: "test-repaired-node", Cores: 4},
			})
			nonce := r.Header.Get("X-M3TAL-Nonce")
			cNonce := r.Header.Get("X-M3TAL-Client-Nonce")
			w.Header().Set("X-M3TAL-Proof", responseProof("default-mesh-token", nonce, cNonce, body, fp))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	addr := server.Listener.Addr().String()

	// 1. Initial peer has explicit override token
	p1 := MeshNode{
		ID:       "node-repaired-id",
		Name:     "Initial Name",
		IP:       addr,
		APIToken: "old-override-token",
	}
	if err := persistPeerUpsert(p1, false, false); err != nil {
		t.Fatalf("persistPeerUpsert failed: %v", err)
	}

	// Configure default pairing token
	cfg := meshConfig{PairingToken: "default-mesh-token", ListenPort: 9321}
	if err := saveMeshConfig(cfg); err != nil {
		t.Fatalf("saveMeshConfig failed: %v", err)
	}

	// 2. Re-pairing with empty token should replace old override and inherit defaults
	paired, err := pairAndPersistPeer(addr, "Re-paired Node", "server", "", "")
	if err != nil {
		t.Fatalf("pairAndPersistPeer failed: %v", err)
	}
	if paired.APIToken != "" {
		t.Fatalf("expected paired node to have cleared override token, got: %+v", paired)
	}

	peers := snapshotPeers()
	if len(peers) != 1 {
		t.Fatalf("expected 1 peer, got: %+v", peers)
	}
	if peers[0].APIToken != "" {
		t.Fatalf("expected persisted peer to have cleared override token, got: %+v", peers[0])
	}
}

func TestPairingWithDifferentTokenSucceedsWhenDefaultTokenConfigured(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	remoteNodes = []MeshNode{}

	// Configure default pairing token
	cfg := meshConfig{PairingToken: "default-shared-token", ListenPort: 9321}
	if err := saveMeshConfig(cfg); err != nil {
		t.Fatalf("saveMeshConfig failed: %v", err)
	}

	// Server expects a different, per-node token
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			nonce := r.Header.Get("X-M3TAL-Nonce")
			clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
			fp := testServerFingerprint(server)
			if r.Header.Get("X-M3TAL-Proof") != requestProof("per-node-custom-token", nonce, clientNonce, fp) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			body, _ := json.Marshal(remoteResponse{
				Name: "per-node-box", Hostname: "per-node-box",
				Telemetry: remoteTelemetry{Hostname: "per-node-box", Cores: 8, RAMTotalGB: 32, StorageTotalGB: 1000},
			})
			w.Header().Set("X-M3TAL-Proof", responseProof("per-node-custom-token", nonce, clientNonce, body, fp))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	addr := server.Listener.Addr().String()
	paired, err := pairAndPersistPeer(addr, "Custom Token Node", "server", "per-node-custom-token", "")
	if err != nil {
		t.Fatalf("pairAndPersistPeer failed with per-node token when default token configured: %v", err)
	}
	if paired.APIToken != "per-node-custom-token" {
		t.Fatalf("expected paired node to have per-node token, got: %s", paired.APIToken)
	}
	// Verify global default token was NOT overwritten
	cfgAfter := loadMeshConfig()
	if cfgAfter.PairingToken != "default-shared-token" {
		t.Fatalf("expected default pairing token to remain unchanged, got: %s", cfgAfter.PairingToken)
	}
}

func TestPasswordOnlyPeerSuppressesTokenInheritance(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	remoteNodes = []MeshNode{}

	// Server A is password-only (never accepts token proof or returns proof)
	var serverA *httptest.Server
	serverA = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			if r.Header.Get("X-M3TAL-Proof") != "" {
				http.Error(w, "password-only server received unexpected token proof", http.StatusBadRequest)
				return
			}
			fp := testServerFingerprint(serverA)
			if !passwordProofValid(r, "pass-only-secret", fp) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			body, _ := json.Marshal(remoteResponse{
				Name: "pass-only-box", Hostname: "pass-only-box",
				Telemetry: remoteTelemetry{Hostname: "pass-only-box", Cores: 4, RAMTotalGB: 16, StorageTotalGB: 500},
			})
			setPasswordAuthProof(w, r, "pass-only-secret", fp, body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer serverA.Close()

	// Server B uses token auth
	var serverB *httptest.Server
	serverB = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			nonce := r.Header.Get("X-M3TAL-Nonce")
			clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
			fp := testServerFingerprint(serverB)
			if r.Header.Get("X-M3TAL-Proof") != requestProof("token-b-secret", nonce, clientNonce, fp) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			body, _ := json.Marshal(remoteResponse{
				Name: "token-box", Hostname: "token-box",
				Telemetry: remoteTelemetry{Hostname: "token-box", Cores: 8, RAMTotalGB: 32, StorageTotalGB: 1000},
			})
			w.Header().Set("X-M3TAL-Proof", responseProof("token-b-secret", nonce, clientNonce, body, fp))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer serverB.Close()

	// 1. Pair Server A with password only
	pairedA, err := pairAndPersistPeer(serverA.Listener.Addr().String(), "Pass Only Peer", "server", "", "pass-only-secret")
	if err != nil {
		t.Fatalf("pair Server A failed: %v", err)
	}
	if pairedA.Password != "pass-only-secret" || pairedA.APIToken != "" || !pairedA.PasswordOnly {
		t.Fatalf("expected Server A to have stored password without token and PasswordOnly=true, got: %+v", pairedA)
	}

	// 2. Pair Server B with token, which sets cfg.PairingToken as default
	pairedB, err := pairAndPersistPeer(serverB.Listener.Addr().String(), "Token Peer", "server", "token-b-secret", "")
	if err != nil {
		t.Fatalf("pair Server B failed: %v", err)
	}
	if pairedB.APIToken != "token-b-secret" {
		t.Fatalf("expected Server B to have stored token, got: %+v", pairedB)
	}

	cfg := loadMeshConfig()
	if cfg.PairingToken != "token-b-secret" {
		t.Fatalf("expected global PairingToken to be set to token-b-secret, got: %s", cfg.PairingToken)
	}

	// 3. Pair Server C (password-only) AFTER global default token is set.
	// pairAndPersistPeer must NOT fall back to cfg.PairingToken or send token proof to Server C.
	var serverC *httptest.Server
	serverC = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			if r.Header.Get("X-M3TAL-Proof") != "" {
				http.Error(w, "pairing token was rejected", http.StatusUnauthorized)
				return
			}
			fp := testServerFingerprint(serverC)
			if !passwordProofValid(r, "server-c-secret", fp) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			body, _ := json.Marshal(remoteResponse{
				Name: "server-c-box", Hostname: "server-c-box",
				Telemetry: remoteTelemetry{Hostname: "server-c-box", Cores: 2, RAMTotalGB: 8, StorageTotalGB: 250},
			})
			setPasswordAuthProof(w, r, "server-c-secret", fp, body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer serverC.Close()

	pairedC, err := pairAndPersistPeer(serverC.Listener.Addr().String(), "Server C", "server", "", "server-c-secret")
	if err != nil {
		t.Fatalf("pair Server C failed with global token present: %v", err)
	}
	if pairedC.Password != "server-c-secret" || pairedC.APIToken != "" || !pairedC.PasswordOnly {
		t.Fatalf("expected Server C to have password only and PasswordOnly=true, got: %+v", pairedC)
	}

	// 4. Refresh remote peers: Servers A and C must NOT inherit cfg.PairingToken and must stay online
	refreshRemotePeers()
	peers := snapshotPeers()
	if len(peers) != 3 {
		t.Fatalf("expected 3 peers after refresh, got: %+v", peers)
	}
	var nodeA, nodeB, nodeC MeshNode
	for _, p := range peers {
		switch p.ID {
		case pairedA.ID:
			nodeA = p
		case pairedB.ID:
			nodeB = p
		case pairedC.ID:
			nodeC = p
		}
	}
	if nodeA.Status != "online" {
		t.Fatalf("expected password-only peer A to remain online after refresh, got status=%s last_seen=%s", nodeA.Status, nodeA.LastSeen)
	}
	if nodeB.Status != "online" {
		t.Fatalf("expected token peer B to remain online after refresh, got status=%s last_seen=%s", nodeB.Status, nodeB.LastSeen)
	}
	if nodeC.Status != "online" {
		t.Fatalf("expected password-only peer C to remain online after refresh, got status=%s last_seen=%s", nodeC.Status, nodeC.LastSeen)
	}
}

func TestDiscoveryPresentsCandidatesRequiringPasswordForExplicitPairing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	remoteNodes = []MeshNode{}

	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			// Password must NEVER be sent during initial discovery probe
			if r.Header.Get("X-M3TAL-Password") != "" || r.Header.Get("X-M3TAL-Password-Proof") != "" {
				http.Error(w, "password must not be sent during discovery probe", http.StatusBadRequest)
				return
			}
			nonce := r.Header.Get("X-M3TAL-Nonce")
			clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
			fp := testServerFingerprint(server)
			if r.Header.Get("X-M3TAL-Proof") != requestProof("matching-shared-token", nonce, clientNonce, fp) {
				http.Error(w, "invalid token proof", http.StatusUnauthorized)
				return
			}
			// Token matches, but node also requires secondary password and signs the 401 response
			w.Header().Set("X-M3TAL-Auth-Status", "password_required")
			w.Header().Set("X-M3TAL-Proof", responseProof("matching-shared-token", nonce, clientNonce, []byte("password required\n"), fp))
			http.Error(w, "password required", http.StatusUnauthorized)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	addr := server.Listener.Addr().String()
	candidateHosts := map[string]string{addr: "password-protected-box"}
	discovered := verifyCandidates([]string{addr}, candidateHosts, []string{"matching-shared-token"}, 9321)
	if len(discovered) != 1 {
		t.Fatalf("expected candidate to be presented for explicit pairing, got: %+v", discovered)
	}
	if discovered[0].Name != "password-protected-box" || discovered[0].IP != addr || !discovered[0].PasswordRequired || discovered[0].Status != "unverified" {
		t.Fatalf("unexpected candidate presentation: %+v", discovered[0])
	}

	// Verify unauthenticated rogue 401 without valid HMAC proof is NEVER listed
	var rogueServer *httptest.Server
	rogueServer = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			w.Header().Set("X-M3TAL-Auth-Status", "password_required")
			http.Error(w, "password required", http.StatusUnauthorized)
			return
		}
		http.NotFound(w, r)
	}))
	defer rogueServer.Close()
	rogueAddr := rogueServer.Listener.Addr().String()
	rogueDiscovered := verifyCandidates([]string{rogueAddr}, nil, []string{"matching-shared-token"}, 9321)
	if len(rogueDiscovered) != 0 {
		t.Fatalf("unauthenticated rogue candidate without HMAC proof must not be listed as discovered: %+v", rogueDiscovered)
	}
}

func TestPairingWithSecondaryPasswordAndDefaultTokenInheritsToken(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	remoteNodes = []MeshNode{}

	cfg := meshConfig{PairingToken: "default-mesh-token", ListenPort: 9321}
	if err := saveMeshConfig(cfg); err != nil {
		t.Fatalf("saveMeshConfig failed: %v", err)
	}

	// Server requires both default-mesh-token AND secondary password
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			nonce := r.Header.Get("X-M3TAL-Nonce")
			clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
			fp := testServerFingerprint(server)
			if r.Header.Get("X-M3TAL-Proof") != requestProof("default-mesh-token", nonce, clientNonce, fp) {
				http.Error(w, "invalid pairing token", http.StatusUnauthorized)
				return
			}
			if !passwordProofValid(r, "secondary-pass", fp) {
				http.Error(w, "invalid password", http.StatusUnauthorized)
				return
			}
			body, _ := json.Marshal(remoteResponse{
				Name: "dual-auth-box", Hostname: "dual-auth-box",
				Telemetry: remoteTelemetry{Hostname: "dual-auth-box", Cores: 4, RAMTotalGB: 16, StorageTotalGB: 500},
			})
			w.Header().Set("X-M3TAL-Proof", responseProof("default-mesh-token", nonce, clientNonce, body, fp))
			setPasswordAuthProof(w, r, "secondary-pass", fp, body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	addr := server.Listener.Addr().String()
	// Leave token blank to inherit default-mesh-token, and enter secondary password
	paired, err := pairAndPersistPeer(addr, "Dual Auth Box", "server", "", "secondary-pass")
	if err != nil {
		t.Fatalf("pairAndPersistPeer failed to inherit default token with secondary password: %v", err)
	}
	if paired.Password != "secondary-pass" || paired.PasswordOnly {
		t.Fatalf("expected node to have secondary password and PasswordOnly=false, got: %+v", paired)
	}

	// Refresh must keep the dual-auth node online
	refreshRemotePeers()
	peers := snapshotPeers()
	if len(peers) != 1 || peers[0].Status != "online" {
		t.Fatalf("expected dual-auth node to remain online, got: %+v", peers)
	}
}

func TestTestNodePasswordOnlyNodeWithDefaultTokenPasses(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	remoteNodes = []MeshNode{}

	// Global default token configured in mesh settings
	cfg := meshConfig{PairingToken: "global-default-token", ListenPort: 9321}
	if err := saveMeshConfig(cfg); err != nil {
		t.Fatal(err)
	}

	// Password-only remote server: rejects tokens, accepts password
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			if r.Header.Get("X-M3TAL-Proof") != "" {
				http.Error(w, "pairing token was rejected", http.StatusUnauthorized)
				return
			}
			fp := testServerFingerprint(server)
			if !passwordProofValid(r, "node-secret", fp) {
				http.Error(w, "invalid password", http.StatusUnauthorized)
				return
			}
			body, _ := json.Marshal(remoteResponse{
				Name: "pass-only-node", Hostname: "pass-only-node",
				Telemetry: remoteTelemetry{Hostname: "pass-only-node", Cores: 2, RAMTotalGB: 8, StorageTotalGB: 250},
			})
			setPasswordAuthProof(w, r, "node-secret", fp, body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	addr := server.Listener.Addr().String()

	// Calling connectAndNegotiateNodeOpts with explicitPass and blank token under default global token
	node, passwordOnly, err := connectAndNegotiateNodeOpts(addr, "", "node-secret", cfg, "", false, true)
	if err != nil {
		t.Fatalf("connectAndNegotiateNode failed to negotiate password-only node: %v", err)
	}
	if !passwordOnly {
		t.Fatalf("expected passwordOnly to be true, got false")
	}
	if node.Name != "pass-only-node" {
		t.Fatalf("unexpected node name: %s", node.Name)
	}
}

func TestTokenRejectedSentinelWrapping(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		http.Error(w, "invalid pairing token", http.StatusUnauthorized)
	}))
	defer server.Close()

	_, err := fetchRemoteWithAuth(server.Listener.Addr().String(), "bad-tok", "", 9321)
	if err == nil {
		t.Fatal("expected unauthorized error")
	}
	if !errors.Is(err, ErrTokenRejected) {
		t.Fatalf("expected error to wrap ErrTokenRejected, got: %v", err)
	}
}

func TestUnsignedResponseWrapsTokenRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			body, _ := json.Marshal(remoteResponse{
				Name: "unauthenticated-node", Hostname: "unauthenticated-node",
				Telemetry: remoteTelemetry{Hostname: "unauthenticated-node", Cores: 2, RAMTotalGB: 4, StorageTotalGB: 100},
			})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	_, err := fetchRemoteWithAuth(server.Listener.Addr().String(), "some-token", "", 9321)
	if err == nil {
		t.Fatal("expected unsigned response error")
	}
	if !errors.Is(err, ErrTokenRejected) {
		t.Fatalf("expected unsigned response to wrap ErrTokenRejected, got: %v", err)
	}
}

func TestMismatchedProofDoesNotWrapTokenRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			w.Header().Set("X-M3TAL-Proof", "forged-or-mismatched-proof")
			body, _ := json.Marshal(remoteResponse{
				Name: "forged-node", Hostname: "forged-node",
				Telemetry: remoteTelemetry{Hostname: "forged-node", Cores: 2, RAMTotalGB: 4, StorageTotalGB: 100},
			})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	_, err := fetchRemoteWithAuth(server.Listener.Addr().String(), "some-token", "", 9321)
	if err == nil {
		t.Fatal("expected mismatched proof error")
	}
	if errors.Is(err, ErrTokenRejected) {
		t.Fatalf("expected mismatched proof to NOT wrap ErrTokenRejected, got: %v", err)
	}
}

func TestFetchRemoteReturnsErrInvalidPassword(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			http.Error(w, "invalid password", http.StatusUnauthorized)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	_, err := fetchRemoteWithAuth(server.Listener.Addr().String(), "some-token", "wrong-pass", 9321, testServerFingerprint(server))
	if err == nil {
		t.Fatal("expected error for invalid password")
	}
	if !errors.Is(err, ErrInvalidPassword) {
		t.Fatalf("expected error to wrap ErrInvalidPassword, got: %v", err)
	}
	if errors.Is(err, ErrTokenRejected) {
		t.Fatalf("expected invalid password to NOT wrap ErrTokenRejected, got: %v", err)
	}
}

func TestDefaultPasswordWithheldFromUnpinnedHostUntilAuthenticated(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := meshConfig{PairingToken: "mesh-shared-token", DefaultPassword: "mesh-default-secret", ListenPort: 9321}

	var firstReqHadProof bool
	var secondReqPasswordValid bool
	reqCount := 0

	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			reqCount++
			nonce := r.Header.Get("X-M3TAL-Nonce")
			clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
			fp := testServerFingerprint(server)
			if r.Header.Get("X-M3TAL-Proof") != requestProof("mesh-shared-token", nonce, clientNonce, fp) {
				http.Error(w, "invalid token proof", http.StatusUnauthorized)
				return
			}
			passProof := r.Header.Get("X-M3TAL-Password-Proof")
			if reqCount == 1 {
				firstReqHadProof = passProof != ""
				if passProof == "" {
					w.Header().Set("X-M3TAL-Auth-Status", "password_required")
					w.Header().Set("X-M3TAL-Proof", responseProof("mesh-shared-token", nonce, clientNonce, []byte("password required\n"), fp))
					http.Error(w, "password required", http.StatusUnauthorized)
					return
				}
			}
			secondReqPasswordValid = passwordProofValid(r, "mesh-default-secret", fp)
			if !secondReqPasswordValid {
				http.Error(w, "invalid password", http.StatusUnauthorized)
				return
			}
			body, _ := json.Marshal(remoteResponse{
				Name: "dual-box", Hostname: "dual-box",
				Telemetry: remoteTelemetry{Hostname: "dual-box", Cores: 4, RAMTotalGB: 16, StorageTotalGB: 500},
			})
			w.Header().Set("X-M3TAL-Proof", responseProof("mesh-shared-token", nonce, clientNonce, body, fp))
			setPasswordAuthProof(w, r, "mesh-default-secret", fp, body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	// 1. Unpinned connection: expectedFingerprint is empty
	node, passwordOnly, err := connectAndNegotiateNode(server.Listener.Addr().String(), "", "", cfg, "", false)
	if err != nil {
		t.Fatalf("expected connectAndNegotiateNode to succeed after authenticated retry: %v", err)
	}
	if passwordOnly {
		t.Fatal("expected passwordOnly to be false")
	}
	if node.Name != "dual-box" {
		t.Fatalf("unexpected node name: %s", node.Name)
	}
	if firstReqHadProof {
		t.Fatal("security violation: password proof was sent on unpinned initial request")
	}
	if !secondReqPasswordValid {
		t.Fatal("expected valid DefaultPassword proof on authenticated retry")
	}
}

func TestDefaultPasswordNotSentToUnauthenticatedRogueHost(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := meshConfig{PairingToken: "mesh-shared-token", DefaultPassword: "mesh-default-secret", ListenPort: 9321}

	var receivedPassword string
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			receivedPassword = r.Header.Get("X-M3TAL-Password-Proof")
			// Rogue host asks for password, but has NO valid token proof
			w.Header().Set("X-M3TAL-Auth-Status", "password_required")
			http.Error(w, "password required", http.StatusUnauthorized)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	_, _, err := connectAndNegotiateNode(server.Listener.Addr().String(), "", "", cfg, "", false)
	if err == nil {
		t.Fatal("expected rogue host connection to fail")
	}
	if receivedPassword != "" {
		t.Fatalf("security violation: DefaultPassword sent to unauthenticated rogue host: %q", receivedPassword)
	}
}

func TestDefaultPasswordNegotiatedWithPinnedHostOnChallenge(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := meshConfig{PairingToken: "mesh-shared-token", DefaultPassword: "mesh-default-secret", ListenPort: 9321}

	var reqCount int
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			reqCount++
			passProof := r.Header.Get("X-M3TAL-Password-Proof")
			nonce := r.Header.Get("X-M3TAL-Nonce")
			clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
			fp := testServerFingerprint(server)
			if reqCount == 1 {
				// Verify no password credential material was sent upfront
				if passProof != "" {
					t.Errorf("security violation: password proof sent upfront")
				}
				w.Header().Set("X-M3TAL-Auth-Status", "password_required")
				w.Header().Set("X-M3TAL-Proof", responseProof("mesh-shared-token", nonce, clientNonce, []byte("password required\n"), fp))
				http.Error(w, "password required", http.StatusUnauthorized)
				return
			}
			if !passwordProofValid(r, "mesh-default-secret", fp) {
				http.Error(w, "invalid password", http.StatusUnauthorized)
				return
			}
			body, _ := json.Marshal(remoteResponse{
				Name: "pinned-box", Hostname: "pinned-box",
				Telemetry: remoteTelemetry{Hostname: "pinned-box", Cores: 4, RAMTotalGB: 16, StorageTotalGB: 500},
			})
			w.Header().Set("X-M3TAL-Proof", responseProof("mesh-shared-token", nonce, clientNonce, body, fp))
			setPasswordAuthProof(w, r, "mesh-default-secret", fp, body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	fp := testServerFingerprint(server)
	node, _, err := connectAndNegotiateNode(server.Listener.Addr().String(), "", "", cfg, fp, false)
	if err != nil {
		t.Fatalf("expected pinned connection to succeed on authenticated retry: %v", err)
	}
	if node.Name != "pinned-box" {
		t.Fatalf("unexpected node name: %s", node.Name)
	}
	if reqCount < 2 {
		t.Fatalf("expected authenticated retry to reach server, got %d requests", reqCount)
	}
}

func TestRefreshRemotePeersWithholdsDefaultPasswordFromUnpinnedPeer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	remoteNodes = []MeshNode{}
	cfg := meshConfig{PairingToken: "mesh-shared-token", DefaultPassword: "mesh-default-secret", ListenPort: 9321}
	if err := saveMeshConfig(cfg); err != nil {
		t.Fatal(err)
	}

	var receivedPassword string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			receivedPassword = r.Header.Get("X-M3TAL-Password-Proof")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	// Peer has empty Fingerprint (unpinned)
	unpinnedPeer := MeshNode{
		ID:          "unpinned-peer-1",
		Name:        "Unpinned Peer",
		IP:          server.Listener.Addr().String(),
		Fingerprint: "",
	}
	if err := persistPeerUpsert(unpinnedPeer, false, false); err != nil {
		t.Fatal(err)
	}

	refreshRemotePeers()
	if receivedPassword != "" {
		t.Fatalf("security violation: refreshRemotePeers sent password proof to unpinned peer")
	}
}

func TestEffectiveCredentialsRequiresPasswordConfiguredOnPeer(t *testing.T) {
	cfg := meshConfig{PairingToken: "default-tok", DefaultPassword: "default-pass"}

	// When peer password is empty, effectiveCredentials does not leak DefaultPassword
	tok, pass := effectiveCredentials("", "", false, cfg)
	if tok != "default-tok" {
		t.Fatalf("expected inherited token 'default-tok', got %q", tok)
	}
	if pass != "" {
		t.Fatalf("security violation: effectiveCredentials returned DefaultPassword: %q", pass)
	}

	// Password configured explicitly on peer is returned
	tok2, pass2 := effectiveCredentials("", "peer-configured-pass", false, cfg)
	if tok2 != "default-tok" || pass2 != "peer-configured-pass" {
		t.Fatalf("expected ('default-tok', 'peer-configured-pass'), got (%q, %q)", tok2, pass2)
	}

	// PasswordOnly mode suppresses token and requires password to be configured on the peer itself
	tok3, pass3 := effectiveCredentials("", "", true, cfg)
	if tok3 != "" || pass3 != "" {
		t.Fatalf("expected ('', ''), got (%q, %q)", tok3, pass3)
	}
	// PasswordOnly with explicit password configured on the peer
	tok3Explicit, pass3Explicit := effectiveCredentials("", "explicit-peer-pass", true, cfg)
	if tok3Explicit != "" || pass3Explicit != "explicit-peer-pass" {
		t.Fatalf("expected ('', 'explicit-peer-pass'), got (%q, %q)", tok3Explicit, pass3Explicit)
	}

	// Peer with custom per-peer token does NOT inherit DefaultPassword
	tok4, pass4 := effectiveCredentials("attacker-custom-token", "", false, cfg)
	if tok4 != "attacker-custom-token" {
		t.Fatalf("expected custom token 'attacker-custom-token', got %q", tok4)
	}
	if pass4 != "" {
		t.Fatalf("security violation: custom token peer inherited DefaultPassword: %q", pass4)
	}

	// Mesh without pairing token does NOT inherit DefaultPassword
	cfgNoTok := meshConfig{PairingToken: "", DefaultPassword: "default-pass"}
	tok5, pass5 := effectiveCredentials("", "", false, cfgNoTok)
	if tok5 != "" || pass5 != "" {
		t.Fatalf("security violation: peer without mesh pairing token inherited DefaultPassword: %q", pass5)
	}
}

func TestDefaultPasswordNotSentOnRetryWhenCustomTokenSupplied(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := meshConfig{PairingToken: "default-mesh-token", DefaultPassword: "mesh-default-secret", ListenPort: 9321}

	var receivedPassword string
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			nonce := r.Header.Get("X-M3TAL-Nonce")
			clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
			fp := testServerFingerprint(server)
			receivedPassword = r.Header.Get("X-M3TAL-Password-Proof")
			// Server only knows attacker-custom-token, signs password_required response
			if r.Header.Get("X-M3TAL-Proof") == requestProof("attacker-custom-token", nonce, clientNonce, fp) {
				w.Header().Set("X-M3TAL-Auth-Status", "password_required")
				w.Header().Set("X-M3TAL-Proof", responseProof("attacker-custom-token", nonce, clientNonce, []byte("password required\n"), fp))
				http.Error(w, "password required", http.StatusUnauthorized)
				return
			}
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	// Calling connectAndNegotiateNode with attacker-custom-token and blank password
	_, _, err := connectAndNegotiateNode(server.Listener.Addr().String(), "attacker-custom-token", "", cfg, "", false)
	if err == nil {
		t.Fatal("expected connection to fail without password")
	}
	if receivedPassword != "" {
		t.Fatalf("security violation: password proof was sent on retry to custom-token peer")
	}
}

func TestRefreshRemotePeersRetainsNegotiatedPinWhenUnpinnedNodeRecovers(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	remoteNodes = []MeshNode{}
	cfg := meshConfig{PairingToken: "mesh-shared-token", DefaultPassword: "mesh-default-secret", ListenPort: 9321}
	if err := saveMeshConfig(cfg); err != nil {
		t.Fatal(err)
	}

	var reqCount int
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			reqCount++
			nonce := r.Header.Get("X-M3TAL-Nonce")
			clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
			fp := testServerFingerprint(server)
			if r.Header.Get("X-M3TAL-Proof") != requestProof("mesh-shared-token", nonce, clientNonce, fp) {
				http.Error(w, "invalid token proof", http.StatusUnauthorized)
				return
			}
			if reqCount == 1 {
				// First request has no password (fingerprint unpinned) -> responds password_required with token proof
				w.Header().Set("X-M3TAL-Auth-Status", "password_required")
				w.Header().Set("X-M3TAL-Proof", responseProof("mesh-shared-token", nonce, clientNonce, []byte("password required\n"), fp))
				http.Error(w, "password required", http.StatusUnauthorized)
				return
			}
			if !passwordProofValid(r, "mesh-default-secret", fp) {
				http.Error(w, "invalid password", http.StatusUnauthorized)
				return
			}
			body, _ := json.Marshal(remoteResponse{
				Name: "recovered-node", Hostname: "recovered-node",
				Telemetry: remoteTelemetry{Hostname: "recovered-node", Cores: 4, RAMTotalGB: 16, StorageTotalGB: 500},
			})
			w.Header().Set("X-M3TAL-Proof", responseProof("mesh-shared-token", nonce, clientNonce, body, fp))
			setPasswordAuthProof(w, r, "mesh-default-secret", fp, body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	addr := server.Listener.Addr().String()
	fp := testServerFingerprint(server)

	// Peer saved with empty fingerprint (unpinned, e.g. after address change while offline)
	unpinnedPeer := MeshNode{
		ID:          "recovered-peer-1",
		Name:        "Recovered Peer",
		IP:          addr,
		Fingerprint: "",
	}
	if err := persistPeerUpsert(unpinnedPeer, false, false); err != nil {
		t.Fatal(err)
	}

	// refreshRemotePeers should run authenticated negotiation retry and retain the pin
	refreshRemotePeers()
	peers := snapshotPeers()
	if len(peers) != 1 || peers[0].Status != "online" {
		t.Fatalf("expected recovered peer to come online, got: %+v", peers)
	}
	if peers[0].Fingerprint != fp {
		t.Fatalf("expected memory peer fingerprint to be pinned to %s, got: %s", fp, peers[0].Fingerprint)
	}

	// Persistent storage must also retain the new pin
	persisted := loadPeers()
	if len(persisted) != 1 || persisted[0].Fingerprint != fp {
		t.Fatalf("expected persisted peer fingerprint to be pinned to %s, got: %s", fp, persisted[0].Fingerprint)
	}
}

func TestPersistPeerFingerprintDoesNotResurrectRemovedPeerOrStaleConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	remoteNodes = []MeshNode{}

	// Test 1: Node was removed/disconnected while in-flight
	if err := persistPeerFingerprint("non-existent-id", "127.0.0.1:9321", "", "", "some-fp"); err != nil {
		t.Fatal(err)
	}
	if len(loadPeers()) != 0 {
		t.Fatalf("expected 0 persisted peers after attempting fingerprint update on non-existent peer, got %d", len(loadPeers()))
	}

	// Test 2: Node exists, but configuration (IP or credentials) changed while in-flight
	existing := MeshNode{
		ID:          "peer-1",
		Name:        "Peer 1",
		IP:          "127.0.0.1:9321",
		APIToken:    "new-token",
		Fingerprint: "",
	}
	if err := persistPeerUpsert(existing, false, false); err != nil {
		t.Fatal(err)
	}
	// Try updating fingerprint with stale expected token "old-stale-token"
	if err := persistPeerFingerprint("peer-1", "127.0.0.1:9321", "old-stale-token", "", "new-fp"); err != nil {
		t.Fatal(err)
	}
	persisted := loadPeers()
	if len(persisted) != 1 || persisted[0].Fingerprint != "" {
		t.Fatalf("expected fingerprint to remain empty due to configuration mismatch, got: %q", persisted[0].Fingerprint)
	}
}

func TestPairingWithDefaultPasswordLeavesStoredPasswordEmptyToTrackSettingsChanges(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	remoteNodes = []MeshNode{}
	cfg := meshConfig{PairingToken: "mesh-shared-token", DefaultPassword: "initial-default-pass", ListenPort: 9321}
	if err := saveMeshConfig(cfg); err != nil {
		t.Fatal(err)
	}

	activeDefaultPass := "initial-default-pass"
	var lastPasswordValid bool
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			passProof := r.Header.Get("X-M3TAL-Password-Proof")
			nonce := r.Header.Get("X-M3TAL-Nonce")
			clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
			fp := testServerFingerprint(server)
			if passProof == "" {
				w.Header().Set("X-M3TAL-Auth-Status", "password_required")
				w.Header().Set("X-M3TAL-Proof", responseProof("mesh-shared-token", nonce, clientNonce, []byte("password required\n"), fp))
				http.Error(w, "password required", http.StatusUnauthorized)
				return
			}
			lastPasswordValid = passwordProofValid(r, activeDefaultPass, fp)
			if !lastPasswordValid {
				http.Error(w, "invalid password", http.StatusUnauthorized)
				return
			}
			body, _ := json.Marshal(remoteResponse{
				Name: "default-pass-node", Hostname: "default-pass-node",
				Telemetry: remoteTelemetry{Hostname: "default-pass-node", Cores: 2, RAMTotalGB: 8, StorageTotalGB: 200},
			})
			w.Header().Set("X-M3TAL-Proof", responseProof("mesh-shared-token", nonce, clientNonce, body, fp))
			setPasswordAuthProof(w, r, activeDefaultPass, fp, body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	// Pair with blank password -> negotiates DefaultPassword retry
	paired, err := pairAndPersistPeer(server.Listener.Addr().String(), "Test Node", "server", "", "")
	if err != nil {
		t.Fatalf("pairing failed: %v", err)
	}
	if paired.Password != "" {
		t.Fatalf("expected stored password to remain empty to track settings changes, got: %q", paired.Password)
	}
	persisted := loadPeers()
	if len(persisted) != 1 || persisted[0].Password != "" {
		t.Fatalf("expected persisted peer password to remain empty, got: %q", persisted[0].Password)
	}

	// Now user rotates DefaultPassword in settings
	activeDefaultPass = "rotated-default-pass"
	cfg.DefaultPassword = "rotated-default-pass"
	if err := saveMeshConfig(cfg); err != nil {
		t.Fatal(err)
	}

	// Subsequent connectAndNegotiateNode should use the new rotated default password
	refreshed, _, err := connectAndNegotiateNode(server.Listener.Addr().String(), "", "", cfg, paired.Fingerprint, false)
	if err != nil {
		t.Fatalf("expected connection with rotated DefaultPassword to succeed: %v", err)
	}
	if refreshed.Status != "online" {
		t.Fatalf("expected node to be online with rotated password, got status %s", refreshed.Status)
	}
	if !lastPasswordValid {
		t.Fatal("expected rotated DefaultPassword proof to be accepted on retry")
	}
}

func TestPairingDetectsConflictWhenIDBelongsToMovedPeerAtDifferentIP(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	remoteNodes = []MeshNode{}
	cfg := meshConfig{PairingToken: "", ListenPort: 9321}
	if err := saveMeshConfig(cfg); err != nil {
		t.Fatal(err)
	}

	var serverA *httptest.Server
	serverA = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			nonce := r.Header.Get("X-M3TAL-Nonce")
			clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
			fp := testServerFingerprint(serverA)
			body, _ := json.Marshal(remoteResponse{
				Name: "shared-host", Hostname: "shared-host",
				Telemetry: remoteTelemetry{Hostname: "shared-host", Cores: 4, RAMTotalGB: 16, StorageTotalGB: 500},
			})
			w.Header().Set("X-M3TAL-Proof", responseProof("mesh-shared-token", nonce, clientNonce, body, fp))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer serverA.Close()

	addrA := serverA.Listener.Addr().String()
	normA, _ := normalizeNodeAddress(addrA, 9321)
	expectedID := stableNodeID(normA, "shared-host")

	// Machine B is currently saved in fleet with expectedID, but its IP was moved to 192.168.1.50
	movedPeer := MeshNode{
		ID:          expectedID,
		Name:        "Moved Machine B",
		IP:          "192.168.1.50:9321",
		Role:        "server",
		Status:      "online",
		APIToken:    "saved-token-b",
		Password:    "saved-pass-b",
		Fingerprint: "fingerprint-b",
	}
	if err := persistPeerUpsert(movedPeer, false, false); err != nil {
		t.Fatal(err)
	}

	// Now try pairing machine A which generates the same ID (expectedID) but is at addrA
	_, err := pairAndPersistPeer(addrA, "Machine A", "server", "mesh-shared-token", "")
	if err == nil {
		t.Fatalf("expected pairing to detect ID conflict with moved peer, but succeeded")
	}
	if !strings.Contains(err.Error(), "conflicts with existing peer") {
		t.Fatalf("unexpected error message: %v", err)
	}

	// Verify global pairing token was NOT updated when pairing was rejected
	currentCfg := loadMeshConfig()
	if currentCfg.PairingToken != "" {
		t.Fatalf("expected global pairing token to remain empty on rejected pairing, got %q", currentCfg.PairingToken)
	}

	// Verify moved peer B at 192.168.1.50:9321 was NOT overwritten or corrupted
	peers := loadPeers()
	if len(peers) != 1 || peers[0].IP != "192.168.1.50:9321" || peers[0].APIToken != "saved-token-b" {
		t.Fatalf("moved peer was corrupted or overwritten: %+v", peers)
	}
}

func TestPairAndPersistPeerRollsBackPeerOnConfigSaveFailure(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("HOME", tempDir)
	remoteNodes = []MeshNode{}

	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeTestChallenge(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/telemetry" {
			nonce := r.Header.Get("X-M3TAL-Nonce")
			clientNonce := r.Header.Get("X-M3TAL-Client-Nonce")
			fp := testServerFingerprint(server)
			body, _ := json.Marshal(remoteResponse{
				Name: "test-rollback-host", Hostname: "test-rollback-host",
				Telemetry: remoteTelemetry{Hostname: "test-rollback-host", Cores: 4, RAMTotalGB: 16, StorageTotalGB: 500},
			})
			w.Header().Set("X-M3TAL-Proof", responseProof("new-pair-token", nonce, clientNonce, body, fp))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	// Initial configuration has empty pairing token
	cfgDir := filepath.Join(tempDir, ".config", "m3tal", "plugins", "mesh")
	if err := os.MkdirAll(cfgDir, 0755); err != nil {
		t.Fatal(err)
	}
	// Make config.json.tmp a directory to ensure saveMeshConfig fails when trying to write tmp file
	if err := os.Mkdir(filepath.Join(cfgDir, "config.json.tmp"), 0755); err != nil {
		t.Fatal(err)
	}

	addr := server.Listener.Addr().String()
	_, err := pairAndPersistPeer(addr, "Rollback Peer", "server", "new-pair-token", "")
	if err == nil {
		t.Fatal("expected pairAndPersistPeer to fail on config save failure")
	}

	// Verify rollback occurred: peer must not exist in memory or on disk
	persisted := loadPeers()
	if len(persisted) != 0 {
		t.Fatalf("expected 0 persisted peers after rollback, got %d", len(persisted))
	}
	inMemory := snapshotPeers()
	if len(inMemory) != 0 {
		t.Fatalf("expected 0 in-memory peers after rollback, got %d", len(inMemory))
	}
}

func TestMeshInboundTelemetryHandler(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	_ = saveMeshConfig(meshConfig{PairingToken: "mesh-inbound-secret", ListenPort: 9321})

	// 1. Issue challenge
	wChallenge := httptest.NewRecorder()
	rChallenge := httptest.NewRequest(http.MethodPost, "/api/v1/challenge", nil)
	rChallenge.RemoteAddr = "192.168.1.50:54321"
	meshChallengeHandler(wChallenge, rChallenge)
	if wChallenge.Code != http.StatusOK {
		t.Fatalf("challenge returned %d", wChallenge.Code)
	}
	var chalResp struct {
		Nonce string `json:"nonce"`
	}
	_ = json.Unmarshal(wChallenge.Body.Bytes(), &chalResp)
	if chalResp.Nonce == "" {
		t.Fatal("empty challenge nonce")
	}

	// 2. Request telemetry with valid proof
	cNonce, _ := newMeshNonce()
	proof := requestProof("mesh-inbound-secret", chalResp.Nonce, cNonce)
	wTel := httptest.NewRecorder()
	rTel := httptest.NewRequest(http.MethodGet, "/api/v1/telemetry", nil)
	rTel.RemoteAddr = "192.168.1.50:54321"
	rTel.Header.Set("X-M3TAL-Nonce", chalResp.Nonce)
	rTel.Header.Set("X-M3TAL-Client-Nonce", cNonce)
	rTel.Header.Set("X-M3TAL-Proof", proof)

	meshTelemetryHandler(wTel, rTel)
	if wTel.Code != http.StatusOK {
		t.Fatalf("telemetry returned %d: %s", wTel.Code, wTel.Body.String())
	}
	var telPayload struct {
		Name      string        `json:"name"`
		Telemetry NodeTelemetry `json:"telemetry"`
	}
	if err := json.Unmarshal(wTel.Body.Bytes(), &telPayload); err != nil {
		t.Fatalf("failed to decode telemetry: %v", err)
	}
	if telPayload.Telemetry.Cores < 1 {
		t.Errorf("expected cores >= 1, got %d", telPayload.Telemetry.Cores)
	}
}

func TestMeshInboundPairHandler(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	remoteNodes = []MeshNode{}
	_ = saveMeshConfig(meshConfig{PairingToken: "pair-secret-token", ListenPort: 9321})

	// 1. Issue challenge
	wChallenge := httptest.NewRecorder()
	rChallenge := httptest.NewRequest(http.MethodPost, "/api/v1/challenge", nil)
	rChallenge.RemoteAddr = "192.168.12.156:45678"
	meshChallengeHandler(wChallenge, rChallenge)
	if wChallenge.Code != http.StatusOK {
		t.Fatalf("challenge returned %d", wChallenge.Code)
	}
	var chalResp struct {
		Nonce string `json:"nonce"`
	}
	_ = json.Unmarshal(wChallenge.Body.Bytes(), &chalResp)

	// 2. Submit pair request
	cNonce, _ := newMeshNonce()
	proof := pairRequestProof("pair-secret-token", chalResp.Nonce, cNonce)
	pairBody := []byte(`{
		"name": "m3tal-Server",
		"hostname": "m3tal-Server",
		"ip": "192.168.12.156:9321",
		"role": "server",
		"token": "peer-offered-key-777",
		"fingerprint": "abc123certfp"
	}`)
	wPair := httptest.NewRecorder()
	rPair := httptest.NewRequest(http.MethodPost, "/api/v1/pair", strings.NewReader(string(pairBody)))
	rPair.RemoteAddr = "192.168.12.156:45678"
	rPair.Header.Set("Content-Type", "application/json")
	rPair.Header.Set("X-M3TAL-Nonce", chalResp.Nonce)
	rPair.Header.Set("X-M3TAL-Client-Nonce", cNonce)
	rPair.Header.Set("X-M3TAL-Proof", proof)

	meshPairHandler(wPair, rPair)
	if wPair.Code != http.StatusOK {
		t.Fatalf("pair handler failed with %d: %s", wPair.Code, wPair.Body.String())
	}

	// Verify node is now in peers and persisted
	peers := loadPeers()
	if len(peers) != 1 {
		t.Fatalf("expected 1 persisted peer, got %d", len(peers))
	}
	if peers[0].Name != "m3tal-Server" || peers[0].IP != "192.168.12.156:9321" {
		t.Errorf("unexpected peer in peers: %+v", peers[0])
	}
	if peers[0].APIToken != "peer-offered-key-777" {
		t.Errorf("expected token peer-offered-key-777, got %q", peers[0].APIToken)
	}
}
