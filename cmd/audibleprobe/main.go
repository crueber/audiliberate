// Command audibleprobe exercises our in-house Audible client against a real
// account: library pagination, AAX download URL, and the AAXC license request.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"audiliberate/internal/audible"
)

func main() {
	authPath := flag.String("auth", defaultAuthPath(), "path to audible.json")
	domain := flag.String("domain", "", "marketplace domain (com, co.uk, de, ...)")
	listLimit := flag.Int("list", 10, "list at most N library items (0 = all)")
	asin := flag.String("asin", "", "ASIN for -download-aax / -license")
	out := flag.String("out", "./downloads", "output dir for -download-aax")
	doDownload := flag.Bool("download-aax", false, "download the ASIN as AAX")
	doDownloadAAXC := flag.Bool("download-aaxc", false, "license and download the ASIN as AAXC")
	doAAXURL := flag.Bool("aax-url", false, "resolve the AAX CDN URL for the ASIN")
	doLicense := flag.Bool("license", false, "request an AAXC license for the ASIN")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	auth, err := audible.LoadAuth(*authPath, *domain)
	if err != nil {
		fatal(err)
	}
	auth.SetDomain(*domain)
	client := audible.New(auth)

	if *doDownload || *doDownloadAAXC || *doAAXURL || *doLicense {
		if *asin == "" {
			fatal(fmt.Errorf("-asin is required"))
		}
	}
	if *doDownloadAAXC {
		lic, err := client.LicenseAAXC(ctx, *asin)
		if err != nil {
			fatal(err)
		}
		if len(lic.Key) != 16 || len(lic.IV) != 16 {
			fatal(fmt.Errorf("license returned no voucher key/iv"))
		}
		if err := os.MkdirAll(*out, 0o755); err != nil {
			fatal(err)
		}
		dest := filepath.Join(*out, safeName(*asin+".aaxc"))
		n, err := client.DownloadFile(ctx, lic.URL, dest)
		if err != nil {
			fatal(err)
		}
		vpath := filepath.Join(*out, safeName(*asin+".voucher.json"))
		vraw, _ := json.MarshalIndent(map[string]string{
			"key": fmt.Sprintf("%x", lic.Key),
			"iv":  fmt.Sprintf("%x", lic.IV),
		}, "", "  ")
		if err := os.WriteFile(vpath, vraw, 0o600); err != nil {
			fatal(err)
		}
		fmt.Printf("downloaded %s (%d bytes) codec=%s voucher=%s\n", dest, n, lic.Codec, vpath)
		return
	}
	if *doAAXURL {
		items, err := client.FullLibrary(ctx, 1000)
		if err != nil {
			fatal(err)
		}
		for i := range items {
			if items[i].ASIN == *asin {
				codec, enhanced, ok := audible.PickAAXCodec(items[i])
				if !ok {
					fatal(audible.ErrNotAAX{Title: items[i].Title})
				}
				loc, err := client.AAXLocation(ctx, *asin, enhanced)
				if err != nil {
					fatal(err)
				}
				fmt.Printf("ASIN=%s codec=%s url_host=%s query=%s\n", *asin, codec, hostOf(loc), queryOf(loc))
				return
			}
		}
		fatal(fmt.Errorf("ASIN %s not found", *asin))
	}
	if *doDownload {
		items, err := client.FullLibrary(ctx, 1000)
		if err != nil {
			fatal(err)
		}
		var item *audible.LibraryItem
		for i := range items {
			if items[i].ASIN == *asin {
				item = &items[i]
				break
			}
		}
		if item == nil {
			fatal(fmt.Errorf("ASIN %s not found in library", *asin))
		}
		codec, enhanced, ok := audible.PickAAXCodec(*item)
		if !ok {
			fatal(audible.ErrNotAAX{Title: item.Title})
		}
		loc, err := client.AAXLocation(ctx, item.ASIN, enhanced)
		if err != nil {
			fatal(err)
		}
		name := safeName(item.ASIN + "-" + codec + ".aax")
		dest := filepath.Join(*out, name)
		n, err := client.DownloadFile(ctx, loc, dest)
		if err != nil {
			fatal(err)
		}
		fmt.Printf("downloaded %s (%d bytes) codec=%s\n", dest, n, codec)
		return
	}
	if *doLicense {
		lic, err := client.LicenseAAXC(ctx, *asin)
		if err != nil {
			fatal(err)
		}
		fmt.Printf("license OK: asin=%s codec=%s url=%s voucher=%v\n", *asin, lic.Codec, short(lic.URL), lic.Voucher != nil)
		return
	}

	items, err := client.FullLibrary(ctx, 1000)
	if err != nil {
		fatal(err)
	}
	fmt.Printf("library: %d items\n", len(items))
	n := len(items)
	if *listLimit > 0 && *listLimit < n {
		n = *listLimit
	}
	for _, it := range items[:n] {
		name, enhanced, ok := audible.PickAAXCodec(it)
		aax := "-"
		if ok {
			aax = name + "/" + enhanced
		}
		fmt.Printf("%-12s ayce=%-5v %-14s aax=%-30s %s — %s\n",
			it.ASIN, it.IsAYCE, it.ContentDeliveryType, aax, trunc(it.Title, 48), it.Author())
	}
}

func defaultAuthPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "audible.json"
	}
	return filepath.Join(home, ".audible", "audible.json")
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

func hostOf(s string) string {
	if u, err := url.Parse(s); err == nil {
		return u.Host
	}
	return "?"
}

func queryOf(s string) string {
	if u, err := url.Parse(s); err == nil {
		q := u.Query()
		// Strip values that look like signatures before printing.
		for k := range q {
			lk := strings.ToLower(k)
			if strings.Contains(lk, "sig") || strings.Contains(lk, "token") ||
				strings.Contains(lk, "cust") || strings.Contains(lk, "encrypt") ||
				strings.Contains(lk, "param") {
				q.Set(k, "<redacted>")
			}
		}
		return q.Encode()
	}
	return "?"
}

func short(s string) string {
	if i := strings.IndexByte(s, '?'); i >= 0 {
		return s[:i]
	}
	return s
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			return '_'
		}
		return r
	}, s)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
