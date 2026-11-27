// Package registry deploys the crproxy private Registry on the Installer Host.
package registry

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kube-dosh/kube-do/internal/atomicfile"
)

const (
	TLSModeSelfSigned = "selfSigned"
	TLSModeProvided   = "provided"

	containerUID = 65532
	containerGID = 65532

	containerConfigPath = "/etc/crproxy/crproxy.yaml"
	containerCertPath   = "/etc/crproxy/tls/server.crt"
	containerKeyPath    = "/etc/crproxy/tls/server.key"
	containerDataDir    = "/var/lib/crproxy"
	adminPasswordEnv    = "CRPROXY_ADMIN_PASSWORD"
)

type Options struct {
	Address string
	DataDir string

	TLSMode  string
	CAFile   string
	CertFile string
	KeyFile  string

	// SourceImage is the cached Docker archive produced by `kube-do download`.
	SourceImage string
	// LocalImage is the build-specific local tag stored in SourceImage and used
	// by the systemd unit.
	LocalImage string
	// RuntimePath is the Podman executable. It is discovered on PATH by default.
	RuntimePath string

	// DryRun renders into OutputDir and skips Podman and systemd.
	DryRun    bool
	OutputDir string

	ProbeTimeout time.Duration
	Runner       func(name string, args ...string) error
	Logf         func(format string, args ...any)
}

type Result struct {
	Reused bool
	Files  []string
}

// Ensure reuses an existing Registry or deploys crproxy from a cached image.
func Ensure(ctx context.Context, opts Options) (Result, error) {
	var res Result
	if opts.Address == "" {
		return res, errors.New("registry address is required")
	}
	if opts.DataDir == "" {
		return res, errors.New("registry data dir is required")
	}
	if opts.DryRun && opts.OutputDir == "" {
		return res, errors.New("output dir is required in dry-run mode")
	}
	if opts.DryRun {
		absoluteOutputDir, err := filepath.Abs(opts.OutputDir)
		if err != nil {
			return res, fmt.Errorf("resolve dry-run output dir: %w", err)
		}
		opts.OutputDir = absoluteOutputDir
	}
	host, _, err := net.SplitHostPort(opts.Address)
	if err != nil {
		return res, fmt.Errorf("registry address must be host:port: %w", err)
	}
	if opts.ProbeTimeout == 0 {
		opts.ProbeTimeout = 5 * time.Second
	}

	caFile := opts.CAFile
	if opts.TLSMode == TLSModeSelfSigned || opts.TLSMode == "" {
		caFile = filepath.Join(opts.certDir(), "ca.crt")
	}
	if !opts.DryRun {
		if err := Probe(ctx, opts.Address, caFile, opts.ProbeTimeout); err == nil {
			logf(opts, "registry %s is reachable; reusing it", opts.Address)
			res.Reused = true
			return res, nil
		} else if portInUse(opts.Address, opts.ProbeTimeout) {
			return res, fmt.Errorf("port %s is in use but the Registry probe failed (existing TLS certificate?): %w", opts.Address, err)
		}
		if !isLocalHost(host) {
			return res, fmt.Errorf("registry %s is not on this Installer Host; deploy it there or point cluster.yaml at a reachable Registry", opts.Address)
		}
	}
	if opts.SourceImage == "" {
		return res, errors.New("registry image archive is missing; run 'kube-do download --binaries-only' first")
	}
	if info, err := os.Stat(opts.SourceImage); err != nil {
		return res, fmt.Errorf("registry image archive %s: %w", opts.SourceImage, err)
	} else if !info.Mode().IsRegular() {
		return res, fmt.Errorf("registry image archive %s is not a regular file", opts.SourceImage)
	}
	if opts.LocalImage == "" {
		return res, errors.New("local registry image reference is required")
	}
	runtimePath, err := opts.runtimePath()
	if err != nil {
		return res, err
	}

	certFile, keyFile, err := ensureTLS(opts, host, &res)
	if err != nil {
		return res, err
	}

	if !opts.DryRun {
		if err := os.MkdirAll(opts.DataDir, 0o750); err != nil {
			return res, fmt.Errorf("create Registry data directory: %w", err)
		}
	}

	config, err := RenderConfig(opts.Address)
	if err != nil {
		return res, err
	}
	configPath := opts.configPath()
	if err := writeFile(configPath, config, 0o644); err != nil {
		return res, err
	}
	res.Files = append(res.Files, configPath)

	envPath := opts.envPath()
	if err := ensureAdminPassword(envPath); err != nil {
		return res, err
	}
	res.Files = append(res.Files, envPath)

	unitPath := opts.unitPath()
	unit := RenderUnit(runtimePath, opts.LocalImage, configPath, envPath, certFile, keyFile, opts.DataDir)
	if err := writeFile(unitPath, unit, 0o644); err != nil {
		return res, err
	}
	res.Files = append(res.Files, unitPath)

	if opts.DryRun {
		logf(opts, "dry-run: wrote registry bundle to %s", opts.OutputDir)
		return res, nil
	}
	if err := prepareContainerPermissions(opts.DataDir, keyFile); err != nil {
		return res, err
	}

	runner := opts.Runner
	if runner == nil {
		runner = defaultRunner
	}
	if err := runner(runtimePath, "load", "--input", opts.SourceImage); err != nil {
		return res, fmt.Errorf("load registry image: %w", err)
	}
	if err := runner("systemctl", "daemon-reload"); err != nil {
		return res, fmt.Errorf("systemctl daemon-reload: %w", err)
	}
	if err := runner("systemctl", "enable", "kube-do-registry.service"); err != nil {
		return res, fmt.Errorf("enable kube-do-registry.service: %w", err)
	}
	if err := runner("systemctl", "restart", "kube-do-registry.service"); err != nil {
		return res, fmt.Errorf("restart kube-do-registry.service: %w", err)
	}
	if err := waitReady(ctx, opts, caFile); err != nil {
		return res, err
	}
	logf(opts, "registry deployed at %s", opts.Address)
	return res, nil
}

func ensureTLS(opts Options, host string, res *Result) (certFile, keyFile string, err error) {
	switch opts.TLSMode {
	case TLSModeSelfSigned, "":
		if err := writeSelfSigned(opts, host, res); err != nil {
			return "", "", err
		}
		return filepath.Join(opts.certDir(), "server.crt"), filepath.Join(opts.certDir(), "server.key"), nil
	case TLSModeProvided:
		if opts.CertFile == "" || opts.KeyFile == "" || opts.CAFile == "" {
			return "", "", errors.New("provided TLS requires caFile, certFile and keyFile")
		}
		for _, f := range []string{opts.CAFile, opts.CertFile, opts.KeyFile} {
			if _, err := os.Stat(f); err != nil {
				return "", "", fmt.Errorf("TLS file %s: %w", f, err)
			}
		}
		certFile = filepath.Join(opts.certDir(), "server.crt")
		keyFile = filepath.Join(opts.certDir(), "server.key")
		for _, item := range []struct {
			source string
			dest   string
			mode   os.FileMode
		}{
			{opts.CertFile, certFile, 0o644},
			{opts.KeyFile, keyFile, 0o600},
		} {
			data, err := os.ReadFile(item.source)
			if err != nil {
				return "", "", fmt.Errorf("read TLS file %s: %w", item.source, err)
			}
			if err := writeFile(item.dest, data, item.mode); err != nil {
				return "", "", err
			}
			res.Files = append(res.Files, item.dest)
		}
		return certFile, keyFile, nil
	default:
		return "", "", fmt.Errorf("unknown TLS mode %q", opts.TLSMode)
	}
}

func (o Options) runtimePath() (string, error) {
	if o.RuntimePath != "" {
		return o.RuntimePath, nil
	}
	if path, err := exec.LookPath("podman"); err == nil {
		return path, nil
	}
	if o.DryRun {
		return "/usr/bin/podman", nil
	}
	return "", errors.New("podman is required to run the crproxy Registry container")
}

func waitReady(ctx context.Context, opts Options, caFile string) error {
	deadline := time.Now().Add(30 * time.Second)
	var lastErr error
	for {
		probeCtx, cancel := context.WithTimeout(ctx, opts.ProbeTimeout)
		lastErr = Probe(probeCtx, opts.Address, caFile, opts.ProbeTimeout)
		cancel()
		if lastErr == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("registry did not become ready at %s: %w", opts.Address, lastErr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func writeSelfSigned(opts Options, host string, res *Result) error {
	dir := opts.certDir()
	caPath := filepath.Join(dir, "ca.crt")
	certPath := filepath.Join(dir, "server.crt")
	keyPath := filepath.Join(dir, "server.key")
	if fileExists(caPath) && fileExists(certPath) && fileExists(keyPath) && certificateUsable(caPath, certPath, keyPath, host) {
		logf(opts, "reusing existing self-signed certificates in %s", dir)
		res.Files = append(res.Files, caPath, certPath, keyPath)
		return nil
	}
	if fileExists(caPath) && fileExists(certPath) && fileExists(keyPath) {
		logf(opts, "existing self-signed certificate does not match %s; regenerating", host)
	}
	caPEM, certPEM, keyPEM, err := GenerateSelfSigned(host)
	if err != nil {
		return fmt.Errorf("generate self-signed certificates: %w", err)
	}
	for _, f := range []struct {
		path string
		data []byte
		mode os.FileMode
	}{
		{caPath, caPEM, 0o644},
		{certPath, certPEM, 0o644},
		{keyPath, keyPEM, 0o600},
	} {
		if err := writeFile(f.path, f.data, f.mode); err != nil {
			return err
		}
		res.Files = append(res.Files, f.path)
	}
	logf(opts, "generated self-signed certificates in %s", dir)
	return nil
}

func certificateUsable(caPath, certPath, keyPath, host string) bool {
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		return false
	}
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return false
	}
	if _, err := tls.LoadX509KeyPair(certPath, keyPath); err != nil {
		return false
	}
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return false
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return false
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		return false
	}
	_, err = cert.Verify(x509.VerifyOptions{
		Roots:     roots,
		DNSName:   host,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	return err == nil
}

// RenderConfig returns the crproxy startup configuration for this Registry.
func RenderConfig(address string) ([]byte, error) {
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("registry address must be host:port: %w", err)
	}
	return []byte(fmt.Sprintf(`server:
  listen: ":%s"
  public_host: %q
  public_scheme: "https"
  tls:
    mode: "file"
    cert_file: %q
    key_file: %q
    min_version: "1.2"
    reload_seconds: 60
    hsts: false
  trusted_proxies: []

auth:
  registry:
    challenge: bearer
    service: crproxy
    allow_anonymous: true
    anonymous_actions:
      - pull
      - push
      - delete
      - catalog
    token_ttl: 5m
  web:
    session_ttl: 12h
    idle_timeout: 30m
  bootstrap_admin:
    username: admin
    password_env: %s

storage:
  root: %s
  max_blob_bytes: 21474836480
  max_manifest_bytes: 4194304
  uploads_ttl: 24h
  max_bytes: 107374182400
  cache_max_bytes: 64424509440
  min_free_bytes: 5368709120
  high_watermark: 0.85
  low_watermark: 0.70
  on_full: bypass
  download_concurrency: 8
  tmp_ttl: 1h
  trash_ttl: 24h
  audit_retention: 2160h

proxy:
  disabled: false
  path_prefix: r

upstreams_seed:
  - id: dockerhub
    name: dockerhub
    endpoint: https://registry-1.docker.io
    route_prefix: dockerhub
    repository_prefix: library
    auth_type: challenge
    tag_ttl: 60s
    request_timeout: 30s
  - id: k8s
    name: k8s
    endpoint: https://registry.k8s.io
    route_prefix: k8s
    auth_type: anonymous
  - id: quay
    name: quay
    endpoint: https://quay.io
    route_prefix: quay
    auth_type: challenge
  - id: ghcr
    name: ghcr
    endpoint: https://ghcr.io
    route_prefix: ghcr
    auth_type: challenge
`, port, address, containerCertPath, containerKeyPath, adminPasswordEnv, containerDataDir)), nil
}

// RenderUnit returns the systemd unit that runs crproxy with Podman.
func RenderUnit(runtimePath, localImage, configPath, envPath, certFile, keyFile, dataDir string) []byte {
	configMount := configPath + ":" + containerConfigPath + ":ro,Z"
	certMount := certFile + ":" + containerCertPath + ":ro,Z"
	keyMount := keyFile + ":" + containerKeyPath + ":ro,Z"
	dataMount := dataDir + ":" + containerDataDir + ":Z"
	return []byte(fmt.Sprintf(`[Unit]
Description=kube-do private container registry (crproxy)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=%s run --replace --name kube-do-registry --network=host --pull=never --read-only --no-healthcheck --tmpfs /tmp:size=64m,mode=1777 --cap-drop=ALL --security-opt=no-new-privileges --user %d:%d --env-file %s -v %s -v %s -v %s -v %s %s
ExecStop=-%s stop --time 30 kube-do-registry
Restart=on-failure
RestartSec=5s
TimeoutStopSec=45s
KillMode=mixed
LimitNOFILE=1048576

[Install]
WantedBy=multi-user.target
`, systemdQuote(runtimePath), containerUID, containerGID, systemdQuote(envPath), systemdQuote(configMount), systemdQuote(certMount), systemdQuote(keyMount), systemdQuote(dataMount), systemdQuote(localImage), systemdQuote(runtimePath)))
}

func ensureAdminPassword(path string) error {
	if data, err := os.ReadFile(path); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if value, ok := strings.CutPrefix(line, adminPasswordEnv+"="); ok && len(value) >= 12 {
				return nil
			}
		}
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return fmt.Errorf("generate crproxy administrator password: %w", err)
	}
	password := base64.RawURLEncoding.EncodeToString(raw)
	return writeFile(path, []byte(adminPasswordEnv+"="+password+"\n"), 0o600)
}

func prepareContainerPermissions(dataDir, keyFile string) error {
	if err := filepath.WalkDir(dataDir, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := os.Chown(path, containerUID, containerGID); err != nil {
			return fmt.Errorf("set ownership on %s: %w", path, err)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("prepare Registry data directory: %w", err)
	}
	if err := os.Chown(keyFile, containerUID, containerGID); err != nil {
		return fmt.Errorf("make Registry TLS key readable by crproxy: %w", err)
	}
	return nil
}

func systemdQuote(value string) string {
	return strconv.Quote(strings.ReplaceAll(value, "%", "%%"))
}

func (o Options) configPath() string {
	if o.DryRun {
		return filepath.Join(o.OutputDir, "crproxy.yaml")
	}
	return "/etc/kube-do/registry/crproxy.yaml"
}

func (o Options) envPath() string {
	if o.DryRun {
		return filepath.Join(o.OutputDir, "crproxy.env")
	}
	return "/etc/kube-do/registry/crproxy.env"
}

func (o Options) certDir() string {
	if o.DryRun {
		return filepath.Join(o.OutputDir, "tls")
	}
	return "/etc/kube-do/registry/tls"
}

func (o Options) unitPath() string {
	if o.DryRun {
		return filepath.Join(o.OutputDir, "kube-do-registry.service")
	}
	return "/etc/systemd/system/kube-do-registry.service"
}

func writeFile(path string, data []byte, mode os.FileMode) error {
	return atomicfile.Write(path, data, mode)
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func isLocalHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ips := []net.IP{}
	if ip := net.ParseIP(host); ip != nil {
		ips = append(ips, ip)
	} else {
		resolved, err := net.LookupIP(host)
		if err != nil {
			return false
		}
		ips = append(ips, resolved...)
	}
	for _, ip := range ips {
		if ip.IsLoopback() {
			return true
		}
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		ipnet, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}
		for _, ip := range ips {
			if ipnet.IP.Equal(ip) {
				return true
			}
		}
	}
	return false
}

func defaultRunner(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func logf(opts Options, format string, args ...any) {
	if opts.Logf != nil {
		opts.Logf(format, args...)
	}
}
