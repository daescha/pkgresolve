package deb

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"
	"github.com/ulikunitz/xz"
)

func testKey(t *testing.T) *openpgp.Entity {
	t.Helper()
	e, err := openpgp.NewEntity("test archive", "", "archive@example.org", nil)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func archive(t *testing.T, signer *openpgp.Entity, tamper bool) *httptest.Server {
	t.Helper()
	var px bytes.Buffer
	w, err := xz.NewWriter(&px)
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte(packages))
	w.Close()
	sum := sha256.Sum256(px.Bytes())
	release := fmt.Sprintf("Suite: trixie\nSHA256:\n %x %d main/binary-amd64/Packages.xz\n", sum, px.Len())
	var in bytes.Buffer
	cw, err := clearsign.Encode(&in, signer.PrivateKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	cw.Write([]byte(release))
	cw.Close()
	body := px.Bytes()
	if tamper {
		body = append(bytes.Clone(body), 0)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/debian/dists/trixie/InRelease", func(w http.ResponseWriter, _ *http.Request) { w.Write(in.Bytes()) })
	mux.HandleFunc("/debian/dists/trixie/main/binary-amd64/Packages.xz", func(w http.ResponseWriter, _ *http.Request) { w.Write(body) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchVerifiesInReleaseAndPackagesThenResolves(t *testing.T) {
	key := testKey(t)
	srv := archive(t, key, false)
	pkgs, err := Fetch(context.Background(), srv.Client(), openpgp.EntityList{key}, srv.URL+"/debian", "trixie", []string{"main"}, []string{"amd64"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := NewIndex(pkgs, "amd64").Resolve([]string{"java"}, false)
	if err != nil || len(got) == 0 {
		t.Fatalf("resolve: %v, %v", got, err)
	}
}

func TestFetchRejects(t *testing.T) {
	key := testKey(t)
	for name, tc := range map[string]struct {
		srv  *httptest.Server
		ring openpgp.EntityList
		want string
	}{
		"unknown signer":    {archive(t, testKey(t), false), openpgp.EntityList{key}, "InRelease"},
		"tampered index":    {archive(t, key, true), openpgp.EntityList{key}, "sha256"},
		"empty keyring":     {archive(t, key, false), nil, "InRelease"},
		"missing component": {archive(t, key, false), openpgp.EntityList{key}, "contrib"},
	} {
		comp := "main"
		if name == "missing component" {
			comp = "contrib"
		}
		_, err := Fetch(context.Background(), tc.srv.Client(), tc.ring, tc.srv.URL+"/debian", "trixie", []string{comp}, []string{"amd64"})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}
