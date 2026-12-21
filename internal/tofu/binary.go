package tofu

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/mikaelhug/kubit/internal/fsx"
	"github.com/mikaelhug/kubit/internal/httpx"
	utilversion "k8s.io/apimachinery/pkg/util/version"
)

const Version = "1.13.12"

var checksums = map[string]string{
	"darwin_arm64": "bf62a19ec5c3b3fbaf7209240abdb6a93e0d446b105977a82c37734799c52151",
	"darwin_amd64": "2c49affe9dee02d066c03ea3c5f50222e89d3116bde0153029f6ce4d9295d033",
	"linux_amd64":  "8b3aaaedb04ee0744419d9af85b19f86f7c2e9573c1624bb6cadd3d7ed4634db",
	"linux_arm64":  "b7e63253f186194c3b6f3a394dc6b80ee3eda728d65014997cc38cec9d40f6cc",
}

var resolved sync.Map

func Binary(ctx context.Context, binDir string) (string, error) {
	key := binDir + "\x00" + Version
	if p, ok := resolved.Load(key); ok {
		if _, err := os.Stat(p.(string)); err == nil {
			return p.(string), nil
		}
		resolved.Delete(key)
	}
	p, err := binary(ctx, binDir)
	if err == nil {
		resolved.Store(key, p)
	}
	return p, err
}

func binary(ctx context.Context, binDir string) (string, error) {
	if p, err := exec.LookPath("tofu"); err == nil && sameMinor(ctx, p) {
		return p, nil
	}
	path := filepath.Join(binDir, "tofu-"+Version)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	downloadMu.Lock()
	defer downloadMu.Unlock()
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	platform := runtime.GOOS + "_" + runtime.GOARCH
	want, ok := checksums[platform]
	if !ok {
		return "", fmt.Errorf("no pinned OpenTofu build for %s; install tofu %s on PATH", platform, Version)
	}
	url := fmt.Sprintf("https://github.com/opentofu/opentofu/releases/download/v%s/tofu_%s_%s.zip", Version, Version, platform)
	var buf bytes.Buffer
	if _, err := httpx.Fetch(ctx, httpx.Download, url, &buf, maxArchive); err != nil {
		return "", err
	}
	archive := buf.Bytes()
	sum := sha256.Sum256(archive)
	if got := hex.EncodeToString(sum[:]); got != want {
		return "", fmt.Errorf("%s: checksum %s does not match pinned %s", url, got, want)
	}
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return "", err
	}
	for _, f := range zr.File {
		if f.Name != "tofu" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		defer rc.Close()
		if err := os.MkdirAll(binDir, 0o700); err != nil {
			return "", err
		}
		if err := fsx.WriteStream(path, 0o700, func(w io.Writer) error {
			_, err := io.Copy(w, io.LimitReader(rc, maxBinary))
			return err
		}); err != nil {
			return "", err
		}
		return path, nil
	}
	return "", fmt.Errorf("%s: no tofu binary in archive", url)
}

const (
	maxArchive = 256 << 20
	maxBinary  = 512 << 20
)

var downloadMu sync.Mutex

func sameMinor(ctx context.Context, path string) bool {
	cmd := exec.CommandContext(ctx, path, "version")
	cmd.Env = childEnv()
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	line, _, _ := strings.Cut(string(out), "\n")
	v, err := utilversion.ParseMajorMinor(strings.TrimPrefix(line, "OpenTofu "))
	return err == nil && v.EqualTo(utilversion.MustParseMajorMinor(Version))
}
