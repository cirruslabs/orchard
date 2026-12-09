package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/crypto/nacl/box"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	key, err := base64.StdEncoding.DecodeString(os.Getenv("GITHUB_SECRET_PUBLIC_KEY"))
	if err != nil || len(key) != 32 {
		return fmt.Errorf("invalid GitHub public key")
	}

	keyID := os.Getenv("GITHUB_SECRET_KEY_ID")
	original := os.Getenv("MACOS_SIGN_P12")
	if keyID == "" || original == "" {
		return fmt.Errorf("missing key ID or original signing bundle")
	}

	completed, err := os.ReadFile(filepath.Join(os.Getenv("RUNNER_TEMP"), "orchard-signing.p12"))
	if err != nil {
		return fmt.Errorf("read completed signing bundle: %w", err)
	}

	if err := os.Mkdir("sealed-secret", 0700); err != nil {
		return err
	}

	for name, value := range map[string]string{
		"original":  original,
		"corrected": base64.StdEncoding.EncodeToString(completed),
	} {
		sealed, err := box.SealAnonymous(nil, []byte(value), (*[32]byte)(key), rand.Reader)
		if err != nil {
			return fmt.Errorf("seal %s bundle: %w", name, err)
		}

		payload, err := json.Marshal(map[string]string{
			"key_id":          keyID,
			"encrypted_value": base64.StdEncoding.EncodeToString(sealed),
		})
		if err != nil {
			return err
		}

		if err := os.WriteFile(filepath.Join("sealed-secret", name+".json"), payload, 0600); err != nil {
			return err
		}
	}

	return nil
}
