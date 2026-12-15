// Command audiblelogin registers a new Audible device via Amazon's external
// browser/PKCE flow, then writes an audible-cli-compatible auth file.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"audiliberate/internal/audible"
	"audiliberate/internal/store"
)

func defaultLoginStatePath() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "audiliberate", "login-state.json")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "audiliberate", "login-state.json")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("audiliberate-login-%d.json", os.Getuid()))
}

func writePrivateFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".audiliberate-tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func main() {
	mode := flag.String("mode", "start", "start or finish")
	state := flag.String("state", defaultLoginStatePath(), "pending login state file")
	response := flag.String("response", "", "final maplanding URL (finish mode)")
	out := flag.String("out", "audible.json", "output auth file (finish mode, no -db)")
	db := flag.String("db", "", "write device directly into this SQLite database")
	country := flag.String("country", "us", "marketplace country code (us, ca, uk, de, ...)")
	withUsername := flag.Bool("with-username", false, "login with an Audible username instead of Amazon")
	noActivation := flag.Bool("no-activation", false, "skip activation-bytes fetch")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	switch *mode {
	case "start":
		s, err := audible.NewLoginSession(*country, *withUsername)
		if err != nil {
			fatal(err)
		}
		raw, _ := json.MarshalIndent(s, "", "  ")
		if err := writePrivateFile(*state, raw); err != nil {
			fatal(err)
		}
		fmt.Println("Open this URL in a browser and sign in:")
		fmt.Println()
		fmt.Println(s.URL)
		fmt.Println()
		fmt.Printf("Then run: audiblelogin -mode finish -state %q -response '<final maplanding URL>' -out <auth.json>\n", *state)
		return

	case "finish":
		if *response == "" {
			fatal(fmt.Errorf("-response is required in finish mode"))
		}
		raw, err := os.ReadFile(*state)
		if err != nil {
			fatal(err)
		}
		var s audible.LoginSession
		if err := json.Unmarshal(raw, &s); err != nil {
			fatal(err)
		}
		code, err := audible.AuthorizationCode(*response)
		if err != nil {
			fatal(err)
		}
		af, err := audible.Register(ctx, &s, code)
		if err != nil {
			fatal(err)
		}
		mp := audible.Marketplaces[s.Marketplace]
		if !*noActivation {
			ab, err := audible.FetchActivationBytes(ctx, af, mp.Domain)
			if err != nil {
				fmt.Fprintln(os.Stderr, "warning: activation bytes:", err)
			} else {
				af.ActivationBytes = ab
			}
		}
		if *db != "" {
			st, err := store.Open(*db)
			if err != nil {
				fatal(err)
			}
			defer st.Close()
			if err := st.SaveAuth(af, s.Marketplace); err != nil {
				fatal(err)
			}
			_ = os.Remove(*state)
			fmt.Printf("registered device for %s / %s in %s  activation_bytes=%v\n",
				s.Marketplace, af.CustomerInfo.Name, *db, af.ActivationBytes != "")
			return
		}
		rawOut, err := json.MarshalIndent(af, "", "  ")
		if err != nil {
			fatal(err)
		}
		if err := writePrivateFile(*out, rawOut); err != nil {
			fatal(err)
		}
		_ = os.Remove(*state)
		fmt.Printf("registered device for %s / %s\n", s.Marketplace, af.CustomerInfo.Name)
		fmt.Printf("wrote %s (0600)  activation_bytes=%v\n", *out, af.ActivationBytes != "")
		return

	default:
		fatal(fmt.Errorf("unknown mode %q (start|finish)", *mode))
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
