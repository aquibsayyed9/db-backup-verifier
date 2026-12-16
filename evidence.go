package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
)

const storageScope = "https://storage.azure.com/.default"

// writeReport writes report.json and returns its path.
func (r *runner) writeReport() (string, error) {
	if err := os.MkdirAll(r.cfg.ReportDir, 0o755); err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(r.rep, "", "  ")
	if err != nil {
		return "", err
	}
	p := filepath.Join(r.cfg.ReportDir, "report.json")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		return "", err
	}
	log.Printf("[report] written to %s", p)
	return p, nil
}

// uploadEvidence copies files to blob storage under
// <yyyy>/<mm>/<test database name>/, signed in with the same Azure identity
// (it needs Storage Blob Data Contributor on the container). Messages go to
// the console only: run.log has already been uploaded or is being uploaded.
func (r *runner) uploadEvidence(ctx context.Context, files ...string) {
	if r.cred == nil {
		fmt.Println("[evidence] WARNING: no Azure credential, skipping upload")
		return
	}
	prefix := fmt.Sprintf("%s/%s", time.Now().UTC().Format("2006/01"), r.testDB)
	for _, f := range files {
		if f == "" {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			fmt.Printf("[evidence] WARNING: %v\n", err)
			continue
		}
		name := path.Join(prefix, filepath.Base(f))
		if err := r.putBlob(ctx, name, data); err != nil {
			fmt.Printf("[evidence] WARNING: upload of %s failed: %v\n", name, err)
			continue
		}
		fmt.Printf("[evidence] uploaded %s/%s\n", r.cfg.EvidenceContainer, name)
	}
}

// putBlob creates a block blob with one PUT (Put Blob, up to 5000 MiB).
func (r *runner) putBlob(ctx context.Context, name string, data []byte) error {
	tk, err := r.cred.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{storageScope}})
	if err != nil {
		return err
	}
	u := url.URL{
		Scheme: "https",
		Host:   r.cfg.EvidenceAccount + ".blob.core.windows.net",
		Path:   "/" + r.cfg.EvidenceContainer + "/" + name,
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tk.Token)
	req.Header.Set("x-ms-version", "2023-11-03")
	req.Header.Set("x-ms-blob-type", "BlockBlob")
	req.Header.Set("Content-Type", contentType(name))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s: %s", resp.Status, bytes.TrimSpace(body))
	}
	return nil
}

func contentType(name string) string {
	if filepath.Ext(name) == ".json" {
		return "application/json"
	}
	return "text/plain; charset=utf-8"
}
