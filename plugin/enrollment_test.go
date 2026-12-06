package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func enrollmentDir(t *testing.T) {
	t.Helper()
	old, _ := os.Getwd()
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(old) })
}

func TestEnrollmentStoresKeyAndPreservesItOnFailure(t *testing.T) {
	enrollmentDir(t)
	code := "0123-4567-89ab-cdef-0123-4567-89ab-cdef"
	secret, _ := enrollmentSecret(code)
	oldClient := client
	t.Cleanup(func() { client = oldClient })
	status, corrupt := 200, false
	client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v1/enroll" || r.URL.Host != "192.168.10.2:19844" {
			t.Fatal(r.URL)
		}
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), code) {
			t.Fatal("code sent in plaintext")
		}
		var proof struct{ Nonce, Proof string }
		json.Unmarshal(raw, &proof)
		if proof.Proof != sign(secret, []byte("request:"+proof.Nonce)) {
			t.Fatal("bad proof")
		}
		block, _ := aes.NewCipher(secret)
		aead, _ := cipher.NewGCM(block)
		iv := make([]byte, 12)
		sealed := aead.Seal(nil, iv, []byte(strings.Repeat("k", 32)), []byte("reply:"+proof.Nonce))
		if corrupt {
			sealed[0] ^= 1
		}
		body, _ := json.Marshal(obj{"iv": hex.EncodeToString(iv), "sealed": hex.EncodeToString(sealed)})
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(string(body))), Header: http.Header{}}, nil
	})}
	if err := enrollBridge(context.Background(), "192.168.10.2", strings.ToUpper(code)); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile("bridge.key")
	info, _ := os.Stat("bridge.key")
	if info.Mode().Perm() != 0600 || strings.TrimSpace(string(before)) != hex.EncodeToString([]byte(strings.Repeat("k", 32))) {
		t.Fatal("bad stored key")
	}
	for _, badStatus := range []int{403, 404, 500, 200} {
		status = badStatus
		corrupt = true
		if err := enrollBridge(context.Background(), "192.168.10.2", code); err == nil {
			t.Fatal("accepted rejection/tampering")
		}
		after, _ := os.ReadFile("bridge.key")
		if string(after) != string(before) {
			t.Fatal("lost working key")
		}
	}
}

func TestEnrollmentFormRejectsStaleHostAndStep(t *testing.T) {
	var f cardFlow
	calls := 0
	enroll := func(context.Context, string, string) error { calls++; return nil }
	run := func(action, host, step, value string) obj {
		raw, _ := json.Marshal(obj{"action": action, "step": step, "value": value})
		return f.handleEnrollment(raw, host, func(context.Context, string, obj) (obj, error) { t.Fatal("unexpected control call"); return nil, nil }, enroll)
	}
	p := run("bridge", "192.168.10.2", "", "")["prompt"].(obj)
	step := p["step"].(string)
	code := strings.Repeat("12", 16)
	run("bridge", "192.168.10.3", step, code)
	run("pair", "192.168.10.2", step, "0000")
	if calls != 0 {
		t.Fatal("stale prompt accepted")
	}
	if run("bridge", "192.168.10.2", step, "bad")["prompt"] == nil {
		t.Fatal("no format retry")
	}
	run("bridge", "192.168.10.2", step, code)
	run("bridge", "192.168.10.2", step, code)
	if calls != 1 {
		t.Fatal(calls)
	}
}
