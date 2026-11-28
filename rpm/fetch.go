package rpm

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"

	"github.com/daescha/pkgresolve/internal/httpget"
)

type repomd struct {
	Data []struct {
		Type     string `xml:"type,attr"`
		Checksum string `xml:"checksum"`
		Location struct {
			Href string `xml:"href,attr"`
		} `xml:"location"`
	} `xml:"data"`
}

// Fetch reads repomd.xml, checked by repomd.xml.asc when keyring is set and by sha256 when sums are given, then primary.
func Fetch(ctx context.Context, c *http.Client, keyring openpgp.EntityList, base, arch string, sums ...string) ([]*Meta, error) {
	base = strings.TrimSuffix(base, "/") + "/"
	raw, err := httpget.Get(ctx, c, base+"repodata/repomd.xml")
	if err != nil {
		return nil, err
	}
	if s := sha256.Sum256(raw); sums != nil && !slices.Contains(sums, hex.EncodeToString(s[:])) {
		return nil, fmt.Errorf("repomd.xml: sha256 not in sums")
	}
	if keyring != nil {
		asc, err := httpget.Get(ctx, c, base+"repodata/repomd.xml.asc")
		if err != nil {
			return nil, err
		}
		if _, err := openpgp.CheckArmoredDetachedSignature(keyring, bytes.NewReader(raw), bytes.NewReader(asc), nil); err != nil {
			return nil, fmt.Errorf("repomd.xml.asc: %w", err)
		}
	}
	var md repomd
	if err := xml.Unmarshal(raw, &md); err != nil {
		return nil, fmt.Errorf("repomd.xml: %w", err)
	}
	for _, d := range md.Data {
		if d.Type != "primary" {
			continue
		}
		body, err := httpget.Get(ctx, c, base+d.Location.Href)
		if err != nil {
			return nil, err
		}
		if s := sha256.Sum256(body); hex.EncodeToString(s[:]) != d.Checksum {
			return nil, fmt.Errorf("%s: sha256 does not match repomd.xml", d.Location.Href)
		}
		var r io.Reader = bytes.NewReader(body)
		switch path.Ext(d.Location.Href) {
		case ".gz":
			r, err = gzip.NewReader(r)
		case ".xz":
			r, err = xz.NewReader(r)
		case ".zst":
			var z *zstd.Decoder
			if z, err = zstd.NewReader(r); err == nil {
				defer z.Close()
				r = z
			}
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", d.Location.Href, err)
		}
		return ParsePrimary(r, arch, base)
	}
	return nil, fmt.Errorf("repomd.xml lists no primary")
}
