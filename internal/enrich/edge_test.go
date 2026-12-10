package enrich_test

import (
	"context"
	"errors"
	"net/netip"
	"testing"

	"github.com/Greg-2600/netweather/internal/enrich"
)

type scriptedResolver struct {
	txt   func(context.Context, string) ([]string, error)
	cname func(context.Context, string) (string, error)
}

func (s scriptedResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	return s.txt(ctx, name)
}

func (s scriptedResolver) LookupCNAME(ctx context.Context, host string) (string, error) {
	return s.cname(ctx, host)
}

func TestOrgSurfacesResolverFailure(t *testing.T) {
	t.Parallel()

	r := &fakeResolver{err: errors.New("servfail")}
	if _, _, err := enrich.Org(context.Background(), r, 64500); err == nil {
		t.Fatal("a resolver failure should surface")
	}
}

func TestHostSurfacesOriginFailure(t *testing.T) {
	t.Parallel()

	r := &fakeResolver{err: errors.New("servfail")}
	_, err := enrich.Host(context.Background(), r, "example.com",
		[]netip.Addr{netip.MustParseAddr("93.184.216.34")})
	if err == nil {
		t.Fatal("a failed origin lookup should surface")
	}
}

func TestHostIgnoresOptionalLookupFailures(t *testing.T) {
	t.Parallel()

	r := scriptedResolver{
		txt: func(_ context.Context, name string) ([]string, error) {
			if name == "93.184.216.34.origin.asn.cymru.com" {
				return []string{"15133 | 93.184.216.0/24 | US | arin | 2008-01-01"}, nil
			}
			return nil, errors.New("organisation unavailable")
		},
		cname: func(context.Context, string) (string, error) {
			return "", errors.New("cname unavailable")
		},
	}

	got, err := enrich.Host(context.Background(), r, "www.example.com",
		[]netip.Addr{netip.MustParseAddr("93.184.216.34")})
	if err != nil {
		t.Fatalf("Host: %v", err)
	}
	if got.ASN != 15133 || got.Prefix != "93.184.216.0/24" {
		t.Fatalf("origin = AS%d %q", got.ASN, got.Prefix)
	}
	if got.ASName != "" || got.ASCountry != "" || got.CDN != "" {
		t.Fatalf("optional labels should stay empty, got %+v", got)
	}
}
