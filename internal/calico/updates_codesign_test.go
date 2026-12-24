package calico

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseDarwinCodeSignInfo(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want darwinCodeSignInfo
	}{
		{
			name: "single_custom_certificate_with_identifier",
			raw: strings.Join([]string{
				"Executable=/Users/alice/.local/bin/calico",
				"Identifier=com.calico.cli",
				"Format=Mach-O thin (arm64)",
				"Signature size=1697",
				"Authority=Calico Local Sign",
				"TeamIdentifier=not set",
			}, "\n"),
			want: darwinCodeSignInfo{
				AdHoc:      false,
				Authority:  "Calico Local Sign",
				Identifier: "com.calico.cli",
			},
		},
		{
			name: "certificate_chain_picks_first_leaf_authority",
			raw: strings.Join([]string{
				"Executable=/Users/alice/.local/bin/calico\r",
				"Identifier=com.calico.node\r",
				"Signature size=4781\r",
				"Authority=Developer ID Application: Example Team (ABCDE12345)\r",
				"Authority=Developer ID Certification Authority\r",
				"Authority=Apple Root CA\r",
			}, "\n"),
			want: darwinCodeSignInfo{
				AdHoc:      false,
				Authority:  "Developer ID Application: Example Team (ABCDE12345)",
				Identifier: "com.calico.node",
			},
		},
		{
			name: "adhoc_signature_detected",
			raw: strings.Join([]string{
				"Executable=/Users/alice/.local/bin/calico",
				"Identifier=calico-55554944abcd",
				"Signature=adhoc",
				"TeamIdentifier=not set",
			}, "\n"),
			want: darwinCodeSignInfo{
				AdHoc:      true,
				Authority:  "",
				Identifier: "calico-55554944abcd",
			},
		},
		{
			name: "unsigned_binary_error_output",
			raw:  "/Users/alice/.local/bin/calico: code object is not signed at all\n",
			want: darwinCodeSignInfo{},
		},
		{
			name: "authority_without_identifier",
			raw:  "Authority=Calico Local Sign\n",
			want: darwinCodeSignInfo{
				Authority: "Calico Local Sign",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseDarwinCodeSignInfo(tc.raw)
			if got != tc.want {
				t.Fatalf("parseDarwinCodeSignInfo() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestReplaceExecutableDarwinCodeSign(t *testing.T) {
	t.Run("non_darwin_skips_codesign", func(t *testing.T) {
		saveUpdateHooks(t)
		updateGOOS = func() string { return "linux" }

		var calls [][]string
		codesignRunCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			calls = append(calls, append([]string{name}, args...))
			return nil, errors.New("must not be called on linux")
		}

		dir := t.TempDir()
		target := filepath.Join(dir, "calico")
		staged := filepath.Join(dir, ".calico.new.1")
		if err := writeExecFile(target, []byte("old-bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := writeExecFile(staged, []byte("new-bin"), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := replaceExecutable(context.Background(), staged, target); err != nil {
			t.Fatalf("replaceExecutable failed: %v", err)
		}
		if len(calls) != 0 {
			t.Fatalf("expected 0 codesign calls on linux, got %v", calls)
		}
		got, err := os.ReadFile(target)
		if err != nil || string(got) != "new-bin" {
			t.Fatalf("target = %q (err=%v), want new-bin", string(got), err)
		}
	})

	t.Run("single_cert_with_identifier_resigns_staged_before_rename", func(t *testing.T) {
		saveUpdateHooks(t)
		updateGOOS = func() string { return "darwin" }

		dir := t.TempDir()
		target := filepath.Join(dir, "calico")
		staged := filepath.Join(dir, ".calico.new.1")
		if err := writeExecFile(target, []byte("old-signed-bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := writeExecFile(staged, []byte("new-unsigned-bin"), 0o755); err != nil {
			t.Fatal(err)
		}

		var calls [][]string
		codesignRunCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			calls = append(calls, append([]string{name}, args...))
			if len(args) >= 2 && args[0] == "-dvv" {
				return []byte("Executable=" + target + "\nIdentifier=com.calico.cli\nSignature size=1697\nAuthority=Calico Local Sign\n"), nil
			}
			// Verify re-signing runs BEFORE os.Rename overwrites target.
			curTarget, err := os.ReadFile(target)
			if err != nil || string(curTarget) != "old-signed-bin" {
				t.Errorf("target already modified before codesign completed: %q (err=%v)", string(curTarget), err)
			}
			curStaged, err := os.ReadFile(staged)
			if err != nil || string(curStaged) != "new-unsigned-bin" {
				t.Errorf("staged missing or wrong content during codesign: %q (err=%v)", string(curStaged), err)
			}
			return []byte(staged + ": replacing existing signature\n"), nil
		}

		if err := replaceExecutable(context.Background(), staged, target); err != nil {
			t.Fatalf("replaceExecutable failed: %v", err)
		}
		wantCalls := [][]string{
			{"codesign", "-dvv", target},
			{"codesign", "--force", "--sign", "Calico Local Sign", "--identifier", "com.calico.cli", staged},
		}
		if !reflect.DeepEqual(calls, wantCalls) {
			t.Fatalf("codesign calls = %#v, want %#v", calls, wantCalls)
		}
		got, err := os.ReadFile(target)
		if err != nil || string(got) != "new-unsigned-bin" {
			t.Fatalf("target = %q (err=%v), want new-unsigned-bin", string(got), err)
		}
		if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("staged should be moved away after rename, stat err=%v", err)
		}
	})

	t.Run("cert_chain_uses_first_authority_and_omits_empty_identifier", func(t *testing.T) {
		saveUpdateHooks(t)
		updateGOOS = func() string { return "darwin" }

		dir := t.TempDir()
		target := filepath.Join(dir, "calico")
		staged := filepath.Join(dir, ".calico.new.2")
		_ = writeExecFile(target, []byte("old"), 0o755)
		_ = writeExecFile(staged, []byte("new"), 0o755)

		var calls [][]string
		codesignRunCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			calls = append(calls, append([]string{name}, args...))
			if len(args) >= 1 && args[0] == "-dvv" {
				return []byte(strings.Join([]string{
					"Authority=Developer ID Application: Example Corp (TEAM123456)",
					"Authority=Developer ID Certification Authority",
					"Authority=Apple Root CA",
				}, "\n")), nil
			}
			return nil, nil
		}

		if err := replaceExecutable(context.Background(), staged, target); err != nil {
			t.Fatalf("replaceExecutable failed: %v", err)
		}
		wantCalls := [][]string{
			{"codesign", "-dvv", target},
			{"codesign", "--force", "--sign", "Developer ID Application: Example Corp (TEAM123456)", staged},
		}
		if !reflect.DeepEqual(calls, wantCalls) {
			t.Fatalf("codesign calls = %#v, want %#v", calls, wantCalls)
		}
	})

	t.Run("adhoc_and_unsigned_skip_resign_with_zero_sign_calls", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			out  string
			err  error
		}{
			{
				name: "adhoc",
				out:  "Executable=/tmp/calico\nIdentifier=calico-5555\nSignature=adhoc\nTeamIdentifier=not set\n",
			},
			{
				name: "unsigned",
				out:  "/tmp/calico: code object is not signed at all\n",
				err:  errors.New("exit status 1"),
			},
			{
				name: "codesign_missing",
				err:  exec.ErrNotFound,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				saveUpdateHooks(t)
				updateGOOS = func() string { return "darwin" }

				dir := t.TempDir()
				target := filepath.Join(dir, "calico")
				staged := filepath.Join(dir, ".calico.new.3")
				_ = writeExecFile(target, []byte("old"), 0o755)
				_ = writeExecFile(staged, []byte("new"), 0o755)

				var calls [][]string
				codesignRunCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
					calls = append(calls, append([]string{name}, args...))
					return []byte(tc.out), tc.err
				}

				if err := replaceExecutable(context.Background(), staged, target); err != nil {
					t.Fatalf("replaceExecutable (%s) failed: %v", tc.name, err)
				}
				wantCalls := [][]string{{"codesign", "-dvv", target}}
				if !reflect.DeepEqual(calls, wantCalls) {
					t.Fatalf("codesign calls = %#v, want only inspect call %#v", calls, wantCalls)
				}
				if got, _ := os.ReadFile(target); string(got) != "new" {
					t.Fatalf("target = %q, want new", string(got))
				}
			})
		}
	})

	t.Run("resign_failure_aborts_and_keeps_original_intact", func(t *testing.T) {
		saveUpdateHooks(t)
		updateGOOS = func() string { return "darwin" }

		dir := t.TempDir()
		target := filepath.Join(dir, "calico")
		staged := filepath.Join(dir, ".calico.new.4")
		_ = writeExecFile(target, []byte("original-signed-binary"), 0o755)
		_ = writeExecFile(staged, []byte("new-binary"), 0o755)

		codesignRunCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if len(args) >= 1 && args[0] == "-dvv" {
				return []byte("Identifier=com.calico.cli\nAuthority=Calico Local Sign\n"), nil
			}
			return []byte("errSecInternalComponent: User interaction is not allowed."), errors.New("exit status 1")
		}

		err := replaceExecutable(context.Background(), staged, target)
		if err == nil {
			t.Fatal("expected error when codesign --force --sign fails")
		}
		if !errors.Is(err, errCodeSignFailed) {
			t.Fatalf("err = %v, want errors.Is(err, errCodeSignFailed)", err)
		}
		formatted := formatUpdateError(err)
		for _, want := range []string{"代码签名失败", "Calico Local Sign", "User interaction is not allowed", "已中止覆盖"} {
			if !strings.Contains(formatted, want) {
				t.Fatalf("formatUpdateError(err) = %q, want substring %q", formatted, want)
			}
		}
		if shouldFallbackNoProxy(&updateOpError{err: err, usedProxy: true}) {
			t.Fatal("shouldFallbackNoProxy must be false for codesign failure")
		}
		if isRetryableUpdateErr(context.Background(), err) {
			t.Fatal("isRetryableUpdateErr must be false for codesign failure")
		}
		if !isLocalNodeUpdateError(formatted) {
			t.Fatalf("isLocalNodeUpdateError(%q) = false, want true", formatted)
		}
		// Original binary must remain completely untouched.
		got, readErr := os.ReadFile(target)
		if readErr != nil || string(got) != "original-signed-binary" {
			t.Fatalf("original binary modified on codesign failure: %q (err=%v)", string(got), readErr)
		}
	})
}

func TestAllThreeUpdatePathsPreserveDarwinCodeSign(t *testing.T) {
	t.Run("path1_downloadReleaseOpts_and_selfUpdate_resign_and_abort_on_failure", func(t *testing.T) {
		saveUpdateHooks(t)
		updateGOOS = func() string { return "darwin" }
		updateMaxAttempts = 1

		dir, exe, newScript, ts := newTestReleaseFixture(t, "v0.4.6", "v0.4.7", nil, nil)
		oldScript, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		version = "v0.4.6"
		releaseRepoURL = ts.URL
		executablePath = func() (string, error) { return exe, nil }
		restarted := make(chan string, 1)
		execUpdated = func(p string) { restarted <- p }

		var mu sync.Mutex
		var signCalls [][]string
		failSign := true
		codesignRunCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			mu.Lock()
			signCalls = append(signCalls, append([]string{name}, args...))
			shouldFail := failSign
			mu.Unlock()
			if len(args) >= 1 && args[0] == "-dvv" {
				return []byte("Identifier=com.calico.cli\nAuthority=Calico Local Sign\nAuthority=Local Root CA\n"), nil
			}
			if shouldFail {
				return []byte("keychain locked"), errors.New("exit status 1")
			}
			return nil, nil
		}

		// 1) Failure aborts selfUpdate, returns relayable=false, cleans temp files, preserves exe.
		srv := &Server{home: dir}
		rec := httptest.NewRecorder()
		srv.selfUpdate(rec, httptest.NewRequest(http.MethodPost, "/api/update", nil))
		if rec.Code != 502 {
			t.Fatalf("selfUpdate codesign fail status = %d, want 502: %s", rec.Code, rec.Body.String())
		}
		var errBody struct {
			Error     string `json:"error"`
			Relayable *bool  `json:"relayable"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(errBody.Error, "代码签名失败") || !strings.Contains(errBody.Error, "keychain locked") {
			t.Fatalf("unexpected error body: %+v", errBody)
		}
		if errBody.Relayable == nil || *errBody.Relayable {
			t.Fatalf("codesign failure must set relayable=false, got %+v", errBody.Relayable)
		}
		if got, _ := os.ReadFile(exe); !bytes.Equal(got, oldScript) {
			t.Fatalf("exe modified after codesign failure: %q", string(got))
		}
		if leftovers, _ := filepath.Glob(filepath.Join(dir, ".calico.new.*")); len(leftovers) != 0 {
			t.Fatalf("temp files leaked after codesign failure: %v", leftovers)
		}

		// 2) Success re-signs staged binary with first Authority + Identifier and replaces exe.
		mu.Lock()
		signCalls = nil
		failSign = false
		mu.Unlock()

		rec2 := httptest.NewRecorder()
		srv.selfUpdate(rec2, httptest.NewRequest(http.MethodPost, "/api/update", nil))
		if rec2.Code != 200 {
			t.Fatalf("selfUpdate codesign ok status = %d, want 200: %s", rec2.Code, rec2.Body.String())
		}
		select {
		case <-restarted:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for execUpdated after selfUpdate")
		}
		if got, _ := os.ReadFile(exe); string(got) != newScript {
			t.Fatalf("exe not updated after successful resign: %q", string(got))
		}
		mu.Lock()
		gotCalls := append([][]string(nil), signCalls...)
		mu.Unlock()
		if len(gotCalls) != 2 || gotCalls[0][1] != "-dvv" || gotCalls[1][3] != "Calico Local Sign" || gotCalls[1][5] != "com.calico.cli" {
			t.Fatalf("unexpected codesign calls in selfUpdate: %#v", gotCalls)
		}
	})

	t.Run("path2_deferred_update_stages_signature_and_aborts_cleanly_on_failure", func(t *testing.T) {
		for _, shouldFail := range []bool{true, false} {
			name := "succeeds"
			if shouldFail {
				name = "aborts_on_failure"
			}
			t.Run(name, func(t *testing.T) {
				saveUpdateHooks(t)
				updateGOOS = func() string { return "darwin" }
				pendingUpdatePollInterval = 15 * time.Millisecond
				updateMaxAttempts = 1

				dir, exe, newScript, ts := newTestReleaseFixture(t, "v0.4.6", "v0.4.7", nil, nil)
				oldScript, err := os.ReadFile(exe)
				if err != nil {
					t.Fatal(err)
				}
				db, err := openDB(filepath.Join(dir, "herd.db"))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { db.Close() })
				st, err := loadState(db, dir)
				if err != nil {
					t.Fatal(err)
				}

				var mu sync.Mutex
				var signCalls [][]string
				codesignRunCmd = func(ctx context.Context, cmdName string, args ...string) ([]byte, error) {
					mu.Lock()
					signCalls = append(signCalls, append([]string{cmdName}, args...))
					mu.Unlock()
					if len(args) >= 1 && args[0] == "-dvv" {
						return []byte("Identifier=com.calico.hub\nAuthority=Calico Local Sign\nAuthority=Intermediate CA\n"), nil
					}
					if shouldFail {
						return []byte("User interaction is not allowed."), errors.New("exit status 1")
					}
					return nil, nil
				}

				restarted := make(chan string, 1)
				version = "v0.4.6"
				releaseRepoURL = ts.URL
				executablePath = func() (string, error) { return exe, nil }
				execUpdated = func(p string) { restarted <- p }

				srv := &Server{home: dir}
				sp := &Super{
					s:    srv,
					db:   db,
					dir:  dir,
					st:   st,
					subs: map[chan struct{}]bool{},
				}
				sp.routerWakeCh = make(chan struct{}, 1)
				srv.sup = sp
				t.Cleanup(func() {
					sp.cancelPendingUpdate(false, false)
					sp.pendingUpdWG.Wait()
					sp.mu.Lock()
					sp.hubUpdating = false
					sp.pendingUpdate = nil
					sp.mu.Unlock()
				})

				// Keep Hub busy initially so POST /api/update queues a pendingUpdate.
				sp.mu.Lock()
				sp.handover = &handover{at: time.Now()}
				sp.mu.Unlock()

				rec := httptest.NewRecorder()
				srv.selfUpdate(rec, httptest.NewRequest(http.MethodPost, "/api/update", nil))
				if rec.Code != http.StatusAccepted {
					t.Fatalf("POST /api/update = %d, want 202: %s", rec.Code, rec.Body.String())
				}
				if shouldFail {
					waitUntil(t, 2*time.Second, "pendingUpdate records codesign failure", func() bool {
						return sp.pendingUpdateView() == nil && sp.lastUpdateErrorView() != nil
					})
					errView := sp.lastUpdateErrorView()
					if errView == nil || !strings.Contains(errView.Error, "代码签名失败") {
						t.Fatalf("lastUpdateErrorView = %+v, want codesign failure", errView)
					}
					select {
					case p := <-restarted:
						t.Fatalf("execUpdated must not be called on codesign failure, got %s", p)
					default:
					}
					if got, _ := os.ReadFile(exe); !bytes.Equal(got, oldScript) {
						t.Fatalf("exe modified on pendingUpdate codesign failure: %q", string(got))
					}
					if leftovers, _ := filepath.Glob(filepath.Join(dir, ".calico.new.*")); len(leftovers) != 0 {
						t.Fatalf("staged temp file leaked: %v", leftovers)
					}
				} else {
					waitUntil(t, 2*time.Second, "signed binary staged during handover", func() bool {
						pu := sp.pendingUpdateView()
						return pu != nil && pu.DownloadState == "ready"
					})
					select {
					case <-restarted:
						t.Fatal("update ran before the handover finished")
					default:
					}
					sp.mu.Lock()
					sp.handover = nil
					sp.notifyPendingUpdateWakeLocked()
					sp.mu.Unlock()
					select {
					case <-restarted:
					case <-time.After(2 * time.Second):
						t.Fatal("timed out waiting for pendingUpdate cutover execUpdated")
					}
					if got, _ := os.ReadFile(exe); string(got) != newScript {
						t.Fatalf("exe not updated after pendingUpdate cutover: %q", string(got))
					}
				}

				mu.Lock()
				gotCalls := append([][]string(nil), signCalls...)
				mu.Unlock()
				if len(gotCalls) != 2 || gotCalls[0][1] != "-dvv" || gotCalls[1][3] != "Calico Local Sign" || gotCalls[1][5] != "com.calico.hub" {
					t.Fatalf("unexpected codesign calls in pendingUpdate cutover: %#v", gotCalls)
				}
			})
		}
	})

	t.Run("path3_installRelayedBinary_resigns_and_aborts_on_failure", func(t *testing.T) {
		saveUpdateHooks(t)
		updateGOOS = func() string { return "darwin" }

		dir := t.TempDir()
		exe := filepath.Join(dir, "calico")
		oldScript := "#!/bin/sh\necho calico v0.4.6\n"
		newScript := "#!/bin/sh\necho calico v0.4.7\n"
		if err := writeExecFile(exe, []byte(oldScript), 0o755); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(newScript))
		wantSHA := hex.EncodeToString(sum[:])

		var calls [][]string
		failSign := true
		codesignRunCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			calls = append(calls, append([]string{name}, args...))
			if len(args) >= 1 && args[0] == "-dvv" {
				return []byte("Identifier=com.calico.node\nAuthority=Calico Local Sign\n"), nil
			}
			if failSign {
				return []byte("errSecAuthFailed"), errors.New("exit status 1")
			}
			return nil, nil
		}

		// 1) Failure aborts relay install, deletes temp file, leaves exe intact.
		err := installRelayedBinary(context.Background(), strings.NewReader(newScript), int64(len(newScript)), "v0.4.7", wantSHA, exe)
		if !errors.Is(err, errCodeSignFailed) {
			t.Fatalf("installRelayedBinary err = %v, want errCodeSignFailed", err)
		}
		if got, _ := os.ReadFile(exe); string(got) != oldScript {
			t.Fatalf("exe modified after relay codesign failure: %q", string(got))
		}
		if leftovers, _ := filepath.Glob(filepath.Join(dir, ".calico.new.*")); len(leftovers) != 0 {
			t.Fatalf("temp files leaked after relay codesign failure: %v", leftovers)
		}

		// 2) Success re-signs staged relay binary and atomically replaces exe.
		calls = nil
		failSign = false
		if err := installRelayedBinary(context.Background(), strings.NewReader(newScript), int64(len(newScript)), "v0.4.7", wantSHA, exe); err != nil {
			t.Fatalf("installRelayedBinary failed on valid codesign: %v", err)
		}
		if got, _ := os.ReadFile(exe); string(got) != newScript {
			t.Fatalf("exe not updated after relay resign: %q", string(got))
		}
		if len(calls) != 2 || calls[0][1] != "-dvv" || calls[1][3] != "Calico Local Sign" || calls[1][5] != "com.calico.node" {
			t.Fatalf("unexpected codesign calls in installRelayedBinary: %#v", calls)
		}
	})
}
