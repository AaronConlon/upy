package github

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func sampleRelease() *GHRelease {
	return &GHRelease{
		Tag: "v0.5.1",
		Assets: []GHAsset{
			{ID: 1, Name: "bundle.zip"},
			{ID: 2, Name: "test-deploy-website-v0.5.1-20260815.zip"},
		},
	}
}

// 精确匹配仍优先 (默认配置 asset: bundle.zip)
func TestFindAssetExact(t *testing.T) {
	a, err := FindAsset(sampleRelease(), "bundle.zip", "test-deploy-website", "test-deploy-website")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != 1 {
		t.Fatalf("期望精确匹配 bundle.zip, 得到 %s", a.Name)
	}
}

// 配置名不存在时, 模糊匹配 "项目名-版本tag-日期.zip"
func TestFindAssetFuzzy(t *testing.T) {
	a, err := FindAsset(sampleRelease(), "whatever.zip", "test-deploy-website", "test-deploy-website")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != 2 {
		t.Fatalf("期望模糊匹配版本化资产, 得到 %s", a.Name)
	}
}

// 项目名不匹配 → 找不到
func TestFindAssetNoMatch(t *testing.T) {
	_, err := FindAsset(sampleRelease(), "whatever.zip", "other-project", "other-project")
	if err == nil {
		t.Fatal("期望报错")
	}
}

// 无项目名线索时仅精确匹配 (自更新场景)
func TestFindAssetExactOnly(t *testing.T) {
	a, err := FindAsset(sampleRelease(), "bundle.zip", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != 1 {
		t.Fatalf("期望精确匹配, 得到 %s", a.Name)
	}
}

func multiAssetRelease() *GHRelease {
	return &GHRelease{
		Tag: "v1.2.0",
		Assets: []GHAsset{
			{ID: 10, Name: "bundle-prod-linux-arm64.zip"},
			{ID: 11, Name: "bundle-test-linux-arm64.zip"},
			{ID: 12, Name: "bundle-prod-linux-x64.zip"},
			{ID: 13, Name: "checksums.txt"},
		},
	}
}

// Glob 单一命中：asset: bundle-test-*.zip 精确锁定 test 包
func TestFindAssetGlobSingleMatch(t *testing.T) {
	a, err := FindAsset(multiAssetRelease(), "bundle-test-*.zip", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != 11 {
		t.Fatalf("期望 glob 命中 bundle-test-linux-arm64.zip, 得到 %s", a.Name)
	}
}

// Glob 多命中：asset: bundle-prod-*.zip → 多个命中取第一个（稳定顺序）
func TestFindAssetGlobMultiMatch(t *testing.T) {
	a, err := FindAsset(multiAssetRelease(), "bundle-prod-*.zip", "", "")
	if err != nil {
		t.Fatal(err)
	}
	// 两个 prod zip 均匹配，应返回第一个 (ID=10)
	if a.ID != 10 {
		t.Fatalf("期望取第一个 glob 命中项, 得到 %s", a.Name)
	}
}

// Glob 无命中：直接报错，不再继续模糊匹配
func TestFindAssetGlobNoMatch(t *testing.T) {
	_, err := FindAsset(multiAssetRelease(), "bundle-staging-*.zip", "", "")
	if err == nil {
		t.Fatal("期望 glob 无命中时报错")
	}
	if !strings.Contains(err.Error(), "glob") {
		t.Fatalf("期望错误信息含 'glob', 实际: %s", err.Error())
	}
}

// Glob 不影响精确匹配：asset 无通配符时走原有精确+模糊逻辑
func TestFindAssetGlobFallbackToExact(t *testing.T) {
	a, err := FindAsset(sampleRelease(), "bundle.zip", "test-deploy-website", "test-deploy-website")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != 1 {
		t.Fatalf("精确匹配仍应优先, 得到 %s", a.Name)
	}
}

func TestPeekLatestTagWithTimeout(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/releases/latest") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"tag_name":"v0.9.0"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()

	oldAPI := apiBase
	apiBase = ts.URL
	defer func() { apiBase = oldAPI }()

	tag := PeekLatestTagWithTimeout("AaronConlon/upy", 2*time.Second)
	if tag != "v0.9.0" {
		t.Fatalf("PeekLatestTagWithTimeout returned %q, want v0.9.0", tag)
	}

	// 测试超时返回空
	slowTs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"tag_name":"v0.9.0"}`))
	}))
	defer slowTs.Close()

	apiBase = slowTs.URL
	timeoutTag := PeekLatestTagWithTimeout("AaronConlon/upy", 10*time.Millisecond)
	if timeoutTag != "" {
		t.Fatalf("PeekLatestTagWithTimeout timeout returned %q, want empty string", timeoutTag)
	}
}

func TestDownloadAssetSuccess(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DEPLOY_GITHUB_TOKEN", "")

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("dummy content"))
	}))
	defer ts.Close()

	dest := filepath.Join(t.TempDir(), "downloaded.bin")
	asset := &GHAsset{Name: "test.bin", URL: ts.URL, Size: int64(len("dummy content"))}
	if err := DownloadAsset("owner/repo", asset, dest); err != nil {
		t.Fatalf("下载期望成功，但返回错误: %v", err)
	}

	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("无法读取目标文件: %v", err)
	}
	if string(data) != "dummy content" {
		t.Fatalf("内容不符合预期: %q", string(data))
	}
}

func TestDownloadAssetIncompleteCleansUp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DEPLOY_GITHUB_TOKEN", "")

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("short")) // 只有 5 字节，但 asset.Size 声明为 100
	}))
	defer ts.Close()

	destDir := t.TempDir()
	dest := filepath.Join(destDir, "corrupted.bin")
	asset := &GHAsset{Name: "corrupted.bin", URL: ts.URL, Size: 100}

	err := DownloadAsset("owner/repo", asset, dest)
	if err == nil {
		t.Fatal("期望因字节数不足报错，但未报错")
	}

	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatalf("下载失败后目标文件不应存在，但发现目标文件仍存在: %v", statErr)
	}

	// 确认没有任何临时文件残留
	entries, _ := os.ReadDir(destDir)
	if len(entries) != 0 {
		t.Fatalf("下载失败后目录应干净，但发现残留条目: %v", entries)
	}
}

func TestDownloadAssetFallback(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DEPLOY_GITHUB_TOKEN", "mock_token")

	// 模拟 public fallback 服务器
	publicServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("fallback success content"))
	}))
	defer publicServer.Close()

	// 模拟 API 服务器返回 500
	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer apiServer.Close()

	origAPIBase := apiBase
	apiBase = apiServer.URL
	defer func() { apiBase = origAPIBase }()

	dest := filepath.Join(t.TempDir(), "fallback.bin")
	asset := &GHAsset{
		ID:   123,
		Name: "fallback.bin",
		URL:  publicServer.URL,
		Size: int64(len("fallback success content")),
	}

	if err := DownloadAsset("owner/repo", asset, dest); err != nil {
		t.Fatalf("API 失败后期望自动降级公共直链成功，但返回错误: %v", err)
	}

	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("无法读取目标文件: %v", err)
	}
	if string(data) != "fallback success content" {
		t.Fatalf("文件内容不匹配: %q", string(data))
	}
}

func TestEnvProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("NO_PROXY", "")
	t.Setenv("ALL_PROXY", "socks5://127.0.0.1:1080")

	// 外部请求应走 ALL_PROXY
	req, _ := http.NewRequest(http.MethodGet, "https://github.com/foo/bar", nil)
	proxyURL, err := envProxy(req)
	if err != nil {
		t.Fatalf("envProxy 失败: %v", err)
	}
	if proxyURL == nil || proxyURL.String() != "socks5://127.0.0.1:1080" {
		t.Fatalf("期望解析到 ALL_PROXY socks5://127.0.0.1:1080, 实际为 %v", proxyURL)
	}

	// 本地 loopback 请求应绕过代理
	reqLocal, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:8080/test", nil)
	proxyLocal, err := envProxy(reqLocal)
	if err != nil {
		t.Fatalf("envProxy loopback 失败: %v", err)
	}
	if proxyLocal != nil {
		t.Fatalf("loopback 请求不应走代理，实际为: %v", proxyLocal)
	}

	// NO_PROXY 匹配的目标应绕过代理
	t.Setenv("NO_PROXY", "example.com,internal.net")
	reqNoProxy, _ := http.NewRequest(http.MethodGet, "https://api.example.com/test", nil)
	proxyNoProxy, err := envProxy(reqNoProxy)
	if err != nil {
		t.Fatalf("envProxy NO_PROXY 失败: %v", err)
	}
	if proxyNoProxy != nil {
		t.Fatalf("NO_PROXY 匹配请求不应走代理，实际为: %v", proxyNoProxy)
	}
}

func TestDownloadAssetResumeOnDisconnect(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DEPLOY_GITHUB_TOKEN", "")

	fullContent := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
	attempts := 0

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		rangeHeader := r.Header.Get("Range")
		if attempts == 1 {
			// 第一次连接：发送前 10 个字节后强制断开连接，模拟网络中断
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Content-Length", strconv.Itoa(len(fullContent)))
			w.WriteHeader(http.StatusOK)
			w.Write(fullContent[:10])
			if hj, ok := w.(http.Hijacker); ok {
				conn, _, _ := hj.Hijack()
				conn.Close()
				return
			}
			return
		}

		// 第二次连接：断点续传，验证从 byte 10 开始请求
		if strings.HasPrefix(rangeHeader, "bytes=10-") {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 10-%d/%d", len(fullContent)-1, len(fullContent)))
			w.WriteHeader(http.StatusPartialContent)
			w.Write(fullContent[10:])
			return
		}

		// 默认完整返回
		w.WriteHeader(http.StatusOK)
		w.Write(fullContent)
	}))
	defer ts.Close()

	dest := filepath.Join(t.TempDir(), "resumed.bin")
	asset := &GHAsset{Name: "resumed.bin", URL: ts.URL, Size: int64(len(fullContent))}
	if err := DownloadAsset("owner/repo", asset, dest); err != nil {
		t.Fatalf("断点续传期望成功，但返回错误: %v", err)
	}

	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("无法读取目标文件: %v", err)
	}
	if string(data) != string(fullContent) {
		t.Fatalf("内容不符合预期: 得到 %q, 期望 %q", string(data), string(fullContent))
	}
	if attempts < 2 {
		t.Fatalf("期望发生重试与续传，实际请求次数: %d", attempts)
	}
}

func TestSelfUpdateProxyURL(t *testing.T) {
	raw := "https://github.com/AaronConlon/upy/releases/download/v0.6.0/upy-linux-x64"
	got, err := selfUpdateProxyURL("upa.example.com", raw)
	if err != nil || got != "https://upa.example.com/"+raw {
		t.Fatalf("incorrect proxy URL: %s %v", got, err)
	}
	gotLocal, err := selfUpdateProxyURL("http://127.0.0.1:17664/", raw)
	if err != nil || gotLocal != "http://127.0.0.1:17664/"+raw {
		t.Fatalf("incorrect local proxy URL: %s %v", gotLocal, err)
	}
	if _, err := selfUpdateProxyURL("", raw); err == nil {
		t.Fatal("expected error for empty proxy base")
	}
	for _, raw := range []string{"http://github.com/AaronConlon/upy/releases/download/v1/a", "https://github.com/other/repo/releases/download/v1/a", "https://github.com.evil/AaronConlon/upy/releases/download/v1/a", "https://user:password@github.com/AaronConlon/upy/releases/download/v1/a", "https://github.com/AaronConlon/upy/releases/download/v1/a?token=secret"} {
		if _, err := selfUpdateProxyURL("https://upa.example.com", raw); err == nil {
			t.Fatalf("unexpected allowed URL: %s", raw)
		}
	}
}

type updateProxyTransport func(*http.Request) (*http.Response, error)

func (f updateProxyTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSelfUpdateProxyDownloadNeverSendsToken(t *testing.T) {
	t.Setenv("DEPLOY_GITHUB_TOKEN", "private-token")
	old := downloadClient.Transport
	defer func() { downloadClient.Transport = old }()
	requests := 0
	downloadClient.Transport = updateProxyTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.Header.Get("Authorization") != "" {
			t.Fatal("GitHub token sent to accelerator")
		}
		if r.URL.Host != "upa.example.com" || !strings.HasPrefix(r.URL.Path, "/https://github.com/AaronConlon/upy/releases/download/") {
			t.Fatalf("unexpected target %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("binary")), ContentLength: 6, Header: make(http.Header)}, nil
	})
	dest := filepath.Join(t.TempDir(), "upy")
	if err := DownloadSelfUpdateAsset("upa.example.com", &GHAsset{URL: "https://github.com/AaronConlon/upy/releases/download/v1/upy-linux-x64", Name: "upy-linux-x64", Size: 6}, dest); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dest)
	if err != nil || string(data) != "binary" || requests != 1 {
		t.Fatalf("unexpected result %q %v requests=%d", data, err, requests)
	}
}

func TestDownloadAssetUsesConfiguredProxyForPublicAndPrivate(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("UPY_CONFIG", cfgPath)
	t.Setenv("UPY_PROXY_URL", "")
	t.Setenv("DEPLOY_GITHUB_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")

	old := downloadClient.Transport
	defer func() { downloadClient.Transport = old }()

	// 1. Public repo without token routes browser_download_url through proxy_url.
	if err := os.WriteFile(cfgPath, []byte("github:\n  proxy_enabled: true\n  proxy_url: http://127.0.0.1:17664\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var gotURL, gotAuth string
	downloadClient.Transport = updateProxyTransport(func(r *http.Request) (*http.Response, error) {
		gotURL = r.URL.String()
		gotAuth = r.Header.Get("Authorization")
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("pub")), ContentLength: 3, Header: make(http.Header)}, nil
	})
	destPub := filepath.Join(t.TempDir(), "pub.tar.gz")
	if err := DownloadAsset("owner/pub", &GHAsset{ID: 1, Name: "pub.tar.gz", URL: "https://github.com/owner/pub/releases/download/v1.0.0/pub.tar.gz", Size: 3}, destPub); err != nil {
		t.Fatal(err)
	}
	if gotURL != "http://127.0.0.1:17664/https://github.com/owner/pub/releases/download/v1.0.0/pub.tar.gz" || gotAuth != "" {
		t.Fatalf("unexpected public proxy request: url=%s auth=%q", gotURL, gotAuth)
	}

	// 2. Private repo with token routes /repos/{owner}/{repo}/releases/assets/{id} through proxy_url with Bearer token.
	if err := os.WriteFile(cfgPath, []byte("github:\n  token: ghp_private_test\n  proxy_enabled: true\n  proxy_url: http://127.0.0.1:17664\n"), 0600); err != nil {
		t.Fatal(err)
	}
	downloadClient.Transport = updateProxyTransport(func(r *http.Request) (*http.Response, error) {
		gotURL = r.URL.String()
		gotAuth = r.Header.Get("Authorization")
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("priv")), ContentLength: 4, Header: make(http.Header)}, nil
	})
	destPriv := filepath.Join(t.TempDir(), "priv.tar.gz")
	if err := DownloadAsset("owner/priv", &GHAsset{ID: 42, Name: "priv.tar.gz", URL: "https://github.com/owner/priv/releases/download/v1.0.0/priv.tar.gz", Size: 4}, destPriv); err != nil {
		t.Fatal(err)
	}
	if gotURL != "http://127.0.0.1:17664/repos/owner/priv/releases/assets/42" || gotAuth != "Bearer ghp_private_test" {
		t.Fatalf("unexpected private proxy request: url=%s auth=%q", gotURL, gotAuth)
	}
}
