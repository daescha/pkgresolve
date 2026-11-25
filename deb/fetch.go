package deb

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ulikunitz/xz"
	"pault.ag/go/debian/control"

	"github.com/daescha/pkgresolve/internal/httpget"
)

type release struct {
	control.Paragraph
	SHA256 []control.SHA256FileHash `delim:"\n" strip:"\n\r\t "`
}

// Fetch reads base/dists/suite/InRelease, verified against keyring, then each listed Packages index it names by SHA256.
func Fetch(ctx context.Context, c *http.Client, keyring openpgp.EntityList, base, suite string, components, archs []string) ([]control.BinaryIndex, error) {
	dist := strings.TrimSuffix(base, "/") + "/dists/" + suite + "/"
	body, err := httpget.Get(ctx, c, dist+"InRelease")
	if err != nil {
		return nil, err
	}
	dec, err := control.NewDecoder(bytes.NewReader(body), &keyring)
	if err != nil {
		return nil, fmt.Errorf("InRelease: %w", err)
	}
	var rel release
	if err := dec.Decode(&rel); err != nil {
		return nil, fmt.Errorf("InRelease: %w", err)
	}
	var out []control.BinaryIndex
	for _, comp := range components {
		for _, arch := range archs {
			stem := comp + "/binary-" + arch + "/Packages"
			i := slices.IndexFunc(rel.SHA256, func(h control.SHA256FileHash) bool {
				return h.Filename == stem+".xz" || h.Filename == stem+".gz" || h.Filename == stem
			})
			if i < 0 {
				return nil, fmt.Errorf("InRelease lists no %s", stem)
			}
			h := rel.SHA256[i]
			raw, err := httpget.Get(ctx, c, dist+h.Filename)
			if err != nil {
				return nil, err
			}
			if s := sha256.Sum256(raw); hex.EncodeToString(s[:]) != h.Hash {
				return nil, fmt.Errorf("%s: sha256 does not match InRelease", h.Filename)
			}
			var r io.Reader = bytes.NewReader(raw)
			switch {
			case strings.HasSuffix(h.Filename, ".xz"):
				r, err = xz.NewReader(r)
			case strings.HasSuffix(h.Filename, ".gz"):
				r, err = gzip.NewReader(r)
			}
			if err != nil {
				return nil, fmt.Errorf("%s: %w", h.Filename, err)
			}
			idx, err := control.ParseBinaryIndex(bufio.NewReader(r))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", h.Filename, err)
			}
			out = append(out, idx...)
		}
	}
	return out, nil
}
