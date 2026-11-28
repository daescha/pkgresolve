package rpm

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
)

func testKey(t *testing.T) *openpgp.Entity {
	t.Helper()
	e, err := openpgp.NewEntity("test repo", "", "repo@example.org", nil)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func repo(t *testing.T, signer *openpgp.Entity, tamper bool) *httptest.Server {
	t.Helper()
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write([]byte(primary))
	w.Close()
	md := fmt.Sprintf(`<repomd><data type="filelists"><checksum type="sha256">x</checksum><location href="repodata/f.xml.gz"/></data>`+
		`<data type="primary"><checksum type="sha256">%x</checksum><location href="repodata/p-primary.xml.gz"/></data></repomd>`, sha256.Sum256(gz.Bytes()))
	var asc bytes.Buffer
	if err := openpgp.ArmoredDetachSign(&asc, signer, strings.NewReader(md), nil); err != nil {
		t.Fatal(err)
	}
	body := gz.Bytes()
	if tamper {
		body = append(bytes.Clone(body), 0)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/repo/repodata/repomd.xml", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(md)) })
	mux.HandleFunc("/repo/repodata/repomd.xml.asc", func(w http.ResponseWriter, _ *http.Request) { w.Write(asc.Bytes()) })
	mux.HandleFunc("/repo/repodata/p-primary.xml.gz", func(w http.ResponseWriter, _ *http.Request) { w.Write(body) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchVerifiesRepomdAndPrimaryThenResolves(t *testing.T) {
	key := testKey(t)
	srv := repo(t, key, false)
	for _, ring := range []openpgp.EntityList{{key}, nil} {
		pkgs, err := Fetch(context.Background(), srv.Client(), ring, srv.URL+"/repo", "x86_64")
		if err != nil {
			t.Fatal(err)
		}
		if pkgs[0].Repo() != srv.URL+"/repo/" {
			t.Fatalf("repo tag %q", pkgs[0].Repo())
		}
		if got, err := NewIndex(pkgs, Options{}).Resolve([]string{"bash"}); err != nil || len(got) != 4 {
			t.Fatalf("resolve: %v, %v", got, err)
		}
	}
}

func TestFetchRejects(t *testing.T) {
	key := testKey(t)
	for name, tc := range map[string]struct {
		srv  *httptest.Server
		want string
	}{
		"unknown signer":   {repo(t, testKey(t), false), "repomd.xml.asc"},
		"tampered primary": {repo(t, key, true), "sha256"},
	} {
		if _, err := Fetch(context.Background(), tc.srv.Client(), openpgp.EntityList{key}, tc.srv.URL+"/repo", "x86_64"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

func TestFetchChecksRepomdAgainstSums(t *testing.T) {
	srv := repo(t, testKey(t), false)
	resp, err := srv.Client().Get(srv.URL + "/repo/repodata/repomd.xml")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	sum := sha256.Sum256(raw)
	if _, err := Fetch(context.Background(), srv.Client(), nil, srv.URL+"/repo", "x86_64", "00", hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	if _, err := Fetch(context.Background(), srv.Client(), nil, srv.URL+"/repo", "x86_64", "00"); err == nil || !strings.Contains(err.Error(), "not in sums") {
		t.Fatalf("err = %v, want not in sums", err)
	}
}
