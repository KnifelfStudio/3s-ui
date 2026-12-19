package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// SettingReleaseSource 是 settings 里发行版来源的键（JSON 的 ReleaseSourceConfig），缺省为官方仓库。
const SettingReleaseSource = "core.release_source"

// ReleaseSourceConfig 说明从哪个 GitHub 仓库的 Releases 取核心、取哪个资产。
// 官方仓库（SagerNet/sing-box）的发行版不带 with_v2ray_api；要保留流量统计，就指向自己编译并发布的仓库，或者手动上传。
type ReleaseSourceConfig struct {
	Repo string `json:"repo"` // owner/repo
	// Asset 是资产名模板：{version}（不带 v）、{os}、{arch} 换成本机的值后与资产名逐字比较。
	Asset string `json:"asset"`
}

// DefaultReleaseSource 是官方仓库与它的资产命名。
var DefaultReleaseSource = ReleaseSourceConfig{Repo: "SagerNet/sing-box", Asset: "sing-box-{version}-{os}-{arch}.tar.gz"}

var (
	// GitHub 的用户名：字母数字与连字符，至多 39 个字符；仓库名：字母数字与 . _ -。它们要拼进 API 的 URL 路径。
	repoRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)
	assetRe    = regexp.MustCompile(`^[A-Za-z0-9._+{}-]{1,128}$`)
	assetVarRe = regexp.MustCompile(`\{[^}]*\}`)
)

// Normalize 校验并清理来源设置（信任边界）：仓库名与资产模板只许窄字符集，模板必须含 {version} 且只用认得的占位符。
func (c ReleaseSourceConfig) Normalize() (ReleaseSourceConfig, error) {
	c.Repo, c.Asset = strings.TrimSpace(c.Repo), strings.TrimSpace(c.Asset)
	if !ValidRepo(c.Repo) {
		return ReleaseSourceConfig{}, invalid("repository must look like owner/repo")
	}
	if !assetRe.MatchString(c.Asset) || !strings.Contains(c.Asset, "{version}") {
		return ReleaseSourceConfig{}, invalid("asset name must contain {version} and only letters, digits and . _ + - { }")
	}
	for _, v := range assetVarRe.FindAllString(c.Asset, -1) {
		if v != "{version}" && v != "{os}" && v != "{arch}" {
			return ReleaseSourceConfig{}, invalid("unknown placeholder %s in the asset name (use {version}, {os}, {arch})", v)
		}
	}
	return c, nil
}

// ValidRepo 判断 repo 是不是 owner/repo 形式的 GitHub 仓库名（窄字符集，可以直接拼进 API 的 URL 路径）。
func ValidRepo(repo string) bool {
	_, name, _ := strings.Cut(repo, "/")
	return repoRe.MatchString(repo) && name != "." && name != ".."
}

// assetName 把模板展开成这个平台、这个版本的资产名。
func (c ReleaseSourceConfig) assetName(version, goos, goarch string) string {
	return strings.NewReplacer("{version}", version, "{os}", goos, "{arch}", goarch).Replace(c.Asset)
}

// Release 是来源里的一个版本，以及它适用于本机的资产（没有匹配的资产时 Asset 为空）。
type Release struct {
	Version     string
	Tag         string
	Prerelease  bool
	PublishedAt time.Time
	Asset       string
	URL         string
	Size        int64
	SHA256      string // GitHub 给出的资产摘要（十六进制）；没有时为空，这样的资产不安装
}

// ReleaseSource 是版本管理对发行版来源的要求：列出版本、下载资产。GitHub 是生产实现，测试换成假的。
type ReleaseSource interface {
	Releases(ctx context.Context, src ReleaseSourceConfig, goos, goarch string) ([]Release, error)
	// Download 把资产写进 w，不超过 limit 字节。校验摘要是调用方的事。
	Download(ctx context.Context, url string, w io.Writer, limit int64) error
}

// GitHub 从 GitHub Releases 列出与下载核心。请求只带固定的 User-Agent，不带任何凭据或用户信息；
// 未认证的 API 每小时 60 次，调用方要缓存列表。
type GitHub struct {
	API    string // 缺省 https://api.github.com，测试指向假服务
	Client *http.Client
}

const (
	githubAPI        = "https://api.github.com"
	listTimeout      = 15 * time.Second
	downloadTimeout  = 10 * time.Minute
	maxReleasesBytes = 16 << 20
	userAgent        = "cantabox"
)

// NewGitHub 返回生产用的来源：下载与重定向都只许 https（资产会 302 到 GitHub 的对象存储）。
func NewGitHub() *GitHub {
	return &GitHub{API: githubAPI, Client: &http.Client{CheckRedirect: httpsOnlyRedirect}}
}

func httpsOnlyRedirect(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" || len(via) >= 5 {
		return errors.New("refusing a non-https or too long redirect")
	}
	return nil
}

type githubRelease struct {
	TagName     string        `json:"tag_name"`
	Draft       bool          `json:"draft"`
	Prerelease  bool          `json:"prerelease"`
	PublishedAt time.Time     `json:"published_at"`
	Assets      []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"` // "sha256:<hex>"
}

func (g *GitHub) Releases(ctx context.Context, src ReleaseSourceConfig, goos, goarch string) ([]Release, error) {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.API+"/repos/"+src.Repo+"/releases?per_page=30", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", userAgent)
	resp, err := g.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list releases of %s: %w", src.Repo, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("list releases of %s: unexpected status %s", src.Repo, resp.Status)
	}
	var raw []githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxReleasesBytes)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("list releases of %s: %w", src.Repo, err)
	}
	return parseReleases(raw, src, goos, goarch), nil
}

// parseReleases 去掉草稿与认不出版本号的标签，给每个版本找本机的资产。
func parseReleases(raw []githubRelease, src ReleaseSourceConfig, goos, goarch string) []Release {
	var out []Release
	for _, r := range raw {
		ver, err := NormalizeVersion(r.TagName)
		if r.Draft || err != nil {
			continue
		}
		rel := Release{Version: ver, Tag: r.TagName, Prerelease: r.Prerelease, PublishedAt: r.PublishedAt}
		want := src.assetName(ver, goos, goarch)
		for _, a := range r.Assets {
			if a.Name != want {
				continue
			}
			rel.Asset, rel.URL, rel.Size = a.Name, a.URL, a.Size
			if hexSum, ok := strings.CutPrefix(a.Digest, "sha256:"); ok && len(hexSum) == 64 {
				rel.SHA256 = strings.ToLower(hexSum)
			}
		}
		out = append(out, rel)
	}
	return out
}

func (g *GitHub) Download(ctx context.Context, url string, w io.Writer, limit int64) error {
	if !strings.HasPrefix(url, "https://") {
		return errors.New("only https downloads are allowed")
	}
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := g.Client.Do(req)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download: unexpected status %s", resp.Status)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if n > limit {
		return fmt.Errorf("download: larger than %d MiB", limit>>20)
	}
	return nil
}
