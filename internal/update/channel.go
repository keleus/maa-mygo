package update

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/assets"
	"github.com/keleus/maa-mygo/internal/ghrelease"
	"github.com/keleus/maa-mygo/internal/store"
)

const (
	upstreamRepositoryID = uint64(384520418)
	alphaBranch          = "dev-v2"
	alphaWorkflow        = ".github/workflows/ci.yml"
	alphaArtifact        = "MAA-macos-runtime-universal"
)

type githubRelease struct {
	Author struct {
		Login string `json:"login"`
	} `json:"author"`
	TargetCommit string        `json:"target_commitish"`
	TagName      string        `json:"tag_name"`
	HTMLURL      string        `json:"html_url"`
	Draft        bool          `json:"draft"`
	Prerelease   bool          `json:"prerelease"`
	Assets       []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	Digest             string `json:"digest"`
	State              string `json:"state"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type build struct {
	backup bool
	number uint64
	commit string
	id     uint64
	size   int64
	digest string
}

type candidate struct {
	release *githubRelease
	build   *build
	backup  bool
}

func (c candidate) core() string {
	if c.release != nil {
		return c.release.TagName
	}
	return ""
}

func (c candidate) description() string {
	if c.release != nil {
		return c.release.TagName
	}
	if c.build.backup {
		return fmt.Sprintf("实时查询受限 · 已核验的备用构建 #%d", c.build.number)
	}
	return fmt.Sprintf("macOS 构建 #%d · %s", c.build.number, c.build.commit[:10])
}

func (c candidate) applicable(current store.Runtime, selected string) (bool, error) {
	if current.Core == "" {
		return true, nil
	}
	if c.build != nil {
		if c.build.backup {
			compatibility := compatibilityTag(current)
			installed, err := parseVersion(compatibility)
			if err != nil {
				return false, err
			}
			ceiling, _ := parseVersion("v6.23.5")
			if compareVersions(installed, ceiling) > 0 {
				return false, nil
			}
		}
		return current.CIRun == nil || *current.CIRun < c.build.number, nil
	}
	target, err := parseVersion(c.release.TagName)
	if err != nil {
		return false, err
	}
	now, err := parseVersion(current.Core)
	if err != nil {
		return false, err
	}
	if current.CIRun != nil {
		return true, nil
	}
	if compareVersions(now, target) == 0 {
		return false, nil
	}
	targetChannel := "stable"
	if len(target.pre) != 0 {
		targetChannel = "beta"
	}
	if runtimeChannel(current) != targetChannel {
		// A deliberate channel selection may move back to an older stable
		// release or from stable to a prerelease.
		return true, nil
	}
	return compareVersions(target, now) > 0, nil
}

func compatibilityTag(rt store.Runtime) string {
	if rt.CIRun != nil {
		if left, hash, ok := strings.Cut(rt.Core, "-g"); ok && len(hash) >= 7 {
			if base, count, ok := cutLast(left, "-"); ok {
				if _, err := strconv.ParseUint(count, 10, 64); err == nil {
					if _, err := parseVersion(base); err == nil {
						return base
					}
				}
			}
		}
	}
	return rt.Core
}

func (u *updater) resolveCandidate(current store.Runtime) (candidate, error) {
	switch u.channel {
	case "stable":
		release, err := u.stableRelease()
		if err != nil {
			return candidate{}, err
		}
		if err := u.validateRelease(release, "stable"); err != nil {
			return candidate{}, err
		}
		return candidate{release: &release}, nil
	case "beta":
		release, err := u.betaRelease()
		if err != nil {
			return candidate{}, err
		}
		if err := u.validateRelease(release, "beta"); err != nil {
			return candidate{}, err
		}
		return candidate{release: &release}, nil
	case "alpha":
		b, err := u.latestBuild(current)
		if err != nil {
			var unavailable *githubUnavailable
			if !errors.As(err, &unavailable) {
				return candidate{}, err
			}
			u.log("内测构建查询失败 · " + err.Error())
			b, err = u.backupBuild()
			if err != nil {
				return candidate{}, unavailable
			}
		}
		return candidate{build: &b, backup: b.backup}, nil
	default:
		return candidate{}, errors.New("未知 MaaCore 渠道")
	}
}

// Stable follows the official latest redirect. Beta gets its exact tag
// from MAA's feed. Both use GitHub's own asset list, never a CDN's digest.
func (u *updater) releasePage(tag string) (githubRelease, error) {
	ctx, cancel := context.WithTimeout(u.ctx, 15*time.Second)
	defer cancel()
	src := ghrelease.Source{Base: u.cfg.releaseBase, Repo: upstreamRepository, Client: u.httpClient()}
	if tag == "" {
		var err error
		tag, _, err = src.Latest(ctx)
		if err != nil {
			return githubRelease{}, err
		}
	}
	v, err := parseVersion(tag)
	if err != nil {
		return githubRelease{}, err
	}
	name := "MAA-" + tag + "-macos-runtime-universal.zip"
	digest, err := src.AssetDigest(ctx, tag, name)
	if err != nil {
		return githubRelease{}, err
	}
	size, err := src.Size(ctx, tag, name)
	if err != nil {
		return githubRelease{}, err
	}
	base := src.Base + "/" + src.Repo + "/releases/"
	return githubRelease{TagName: tag, HTMLURL: base + "tag/" + tag, Prerelease: len(v.pre) > 0,
		Assets: []githubAsset{{Name: name, Size: size, Digest: digest, BrowserDownloadURL: base + "download/" + tag + "/" + name}}}, nil
}

func (u *updater) releaseMetadata(tag string) (githubRelease, error) {
	endpoint := "latest"
	if tag != "" {
		endpoint = "tags/" + tag
	}
	raw := u.cfg.githubAPI + "/repos/" + upstreamRepository + "/releases/" + endpoint
	var release githubRelease
	data, cliErr := ghrelease.Metadata(u.ctx, raw, maxMetadata)
	if data != nil {
		err := decodeMetadata(data, &release)
		return release, err
	}
	var limit *ghrelease.LimitError
	if cliErr != nil && !errors.As(cliErr, &limit) {
		return release, cliErr
	}
	page, err := u.releasePage(tag)
	if err == nil {
		return page, nil
	}
	if cliErr != nil || errors.As(err, &limit) {
		return release, errors.Join(cliErr, err)
	}
	// The CLI was already tried. Use anonymous HTTP only if the page failed.
	err = u.getJSON(raw, maxMetadata, false, &release)
	return release, err
}

func (u *updater) stableRelease() (githubRelease, error) {
	release, err := u.releaseMetadata("")
	if err == nil {
		return release, nil
	}
	if u.ctx.Err() != nil {
		return githubRelease{}, contextError(u.ctx)
	}
	return u.mirroredRelease("stable")
}

func (u *updater) betaRelease() (githubRelease, error) {
	info, tag, err := u.versionMirror("beta")
	if err != nil {
		return githubRelease{}, fmt.Errorf("无法获取官网公测版本: %w", err)
	}
	release, err := u.releaseMetadata(tag)
	if err != nil {
		if u.ctx.Err() != nil {
			return githubRelease{}, contextError(u.ctx)
		}
		return u.releaseFromMirror(info, tag)
	}
	if release.TagName != tag {
		return githubRelease{}, errors.New("GitHub 的版本与官网公测清单不一致")
	}
	return release, nil
}

func (u *updater) mirroredRelease(channel string) (githubRelease, error) {
	info, tag, err := u.versionMirror(channel)
	if err != nil {
		return githubRelease{}, err
	}
	return u.releaseFromMirror(info, tag)
}

type versionInfo struct {
	Version string          `json:"version"`
	Details json.RawMessage `json:"details"`
}

func (u *updater) versionMirror(channel string) (versionInfo, string, error) {
	var info versionInfo
	if err := u.getJSON(u.cfg.otaAPI+"/version/"+channel+".json", maxMetadata, false, &info); err != nil {
		return versionInfo{}, "", err
	}
	if _, err := parseVersion(info.Version); err != nil {
		return versionInfo{}, "", errors.New("官网返回的 MaaCore 版本无效")
	}
	var details struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.Unmarshal(info.Details, &details); err != nil {
		return versionInfo{}, "", errors.New("官网发布详情格式错误")
	}
	expected := u.cfg.releaseBase + "/" + upstreamRepository + "/releases/tag/" + info.Version
	if details.TagName != info.Version || details.HTMLURL != expected {
		return versionInfo{}, "", errors.New("官网清单与官方发布仓库不符")
	}
	return info, info.Version, nil
}

func (u *updater) releaseFromMirror(info versionInfo, tag string) (githubRelease, error) {
	var release githubRelease
	if len(info.Details) == 0 || json.Unmarshal(info.Details, &release) != nil {
		return githubRelease{}, errors.New("官网缺少发布详情")
	}
	if release.TagName != tag {
		return githubRelease{}, errors.New("官网发布版本不一致")
	}
	// Maa's mirror historically omitted GitHub's digest.  This one exact
	// archive was audited and shipped by the previous client; no other missing
	// digest is invented or accepted.
	if tag == "v6.23.5" {
		for i := range release.Assets {
			if release.Assets[i].Name == "MAA-v6.23.5-macos-runtime-universal.zip" && release.Assets[i].Digest == "" {
				release.Assets[i].Digest = "sha256:30a5bd436f4312a1d26d9e5a58d916a8d35996658871c8213d81f0a3fac72760"
			}
		}
	}
	return release, nil
}

func (u *updater) validateRelease(release githubRelease, channel string) error {
	version, err := parseVersion(release.TagName)
	if err != nil {
		return errors.New("GitHub 没有返回有效版本")
	}
	if release.Draft {
		return errors.New("无法安装未发布的核心")
	}
	if channel == "stable" && (len(version.pre) != 0 || release.Prerelease) {
		return errors.New("稳定版渠道不能安装预发布核心")
	}
	if len(version.pre) != 0 && !strings.HasPrefix(version.pre[0], "beta") && !strings.HasPrefix(version.pre[0], "rc") {
		return errors.New("公测清单中的版本类型不符")
	}
	name := "MAA-" + release.TagName + "-macos-runtime-universal.zip"
	_, err = u.asset(release, name)
	if err != nil {
		return fmt.Errorf("%s %s 尚未发布 macOS 运行库，已保留现有版本: %w", channelLabel(channel), release.TagName, err)
	}
	return nil
}

func (u *updater) asset(release githubRelease, name string) (releaseAsset, error) {
	for _, item := range release.Assets {
		if item.Name != name {
			continue
		}
		if err := validateDigest(item.Digest); err != nil {
			return releaseAsset{}, err
		}
		if item.Size <= 0 || item.Size >= maxReleaseArchive {
			return releaseAsset{}, errors.New("发布包大小异常")
		}
		expected := u.cfg.releaseBase + "/" + upstreamRepository + "/releases/download/" + release.TagName + "/" + name
		if item.BrowserDownloadURL != expected {
			return releaseAsset{}, errors.New("发布附件地址不符")
		}
		return releaseAsset{url: expected, size: item.Size, digest: item.Digest}, nil
	}
	return releaseAsset{}, fmt.Errorf("未找到 %s", name)
}

type workflowRuns struct {
	Runs []workflowRun `json:"workflow_runs"`
}

type repositoryInfo struct {
	ID       uint64 `json:"id"`
	FullName string `json:"full_name"`
}

type workflowRun struct {
	ID             uint64         `json:"id"`
	Event          string         `json:"event"`
	HeadBranch     string         `json:"head_branch"`
	Path           string         `json:"path"`
	Status         string         `json:"status"`
	Conclusion     string         `json:"conclusion"`
	HeadSHA        string         `json:"head_sha"`
	RunNumber      uint64         `json:"run_number"`
	Repository     repositoryInfo `json:"repository"`
	HeadRepository repositoryInfo `json:"head_repository"`
}

type artifactsResponse struct {
	Artifacts []workflowArtifact `json:"artifacts"`
}

type workflowArtifact struct {
	ID                 uint64      `json:"id"`
	Name               string      `json:"name"`
	Expired            bool        `json:"expired"`
	CreatedAt          string      `json:"created_at"`
	ExpiresAt          string      `json:"expires_at"`
	ArchiveDownloadURL string      `json:"archive_download_url"`
	Size               int64       `json:"size_in_bytes"`
	Digest             string      `json:"digest"`
	WorkflowRun        artifactRun `json:"workflow_run"`
}

type artifactRun struct {
	ID               uint64 `json:"id"`
	RepositoryID     uint64 `json:"repository_id"`
	HeadRepositoryID uint64 `json:"head_repository_id"`
	HeadBranch       string `json:"head_branch"`
	HeadSHA          string `json:"head_sha"`
}

func trustedRun(run workflowRun) bool {
	return run.ID > 0 && run.RunNumber > 0 && run.Event == "push" && run.Path == alphaWorkflow &&
		run.HeadBranch == alphaBranch && run.Status == "completed" && run.Conclusion == "success" &&
		run.Repository.ID == upstreamRepositoryID && run.Repository.FullName == upstreamRepository &&
		run.HeadRepository.ID == upstreamRepositoryID && run.HeadRepository.FullName == upstreamRepository &&
		len(run.HeadSHA) == 40 && isHex(run.HeadSHA)
}

func isHex(value string) bool {
	for _, c := range []byte(value) {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return value != ""
}

func (u *updater) latestBuild(current store.Runtime) (build, error) {
	base := u.cfg.githubAPI + "/repos/" + upstreamRepository + "/actions"
	var runs workflowRuns
	query := base + "/workflows/ci.yml/runs?branch=" + alphaBranch + "&event=push&status=success&per_page=5"
	if err := u.getJSON(query, maxMetadata, true, &runs); err != nil {
		return build{}, fmt.Errorf("无法获取官方 macOS 内测构建: %w", err)
	}
	var selected *workflowRun
	for i := range runs.Runs {
		if trustedRun(runs.Runs[i]) && (selected == nil || runs.Runs[i].RunNumber > selected.RunNumber) {
			selected = &runs.Runs[i]
		}
	}
	if selected == nil {
		return build{}, errors.New("未找到符合条件的官方 macOS 内测构建")
	}
	// No asset will be fetched when the installed runtime is already current.
	if current.CIRun != nil && *current.CIRun >= selected.RunNumber && u.coreReady(current) {
		return build{number: selected.RunNumber, commit: selected.HeadSHA}, nil
	}
	var artifacts artifactsResponse
	if err := u.getJSON(fmt.Sprintf("%s/runs/%d/artifacts", base, selected.ID), maxMetadata, true, &artifacts); err != nil {
		return build{}, err
	}
	return u.parseBuild(*selected, artifacts, false)
}

func (u *updater) parseBuild(run workflowRun, artifacts artifactsResponse, backup bool) (build, error) {
	if !trustedRun(run) {
		return build{}, errors.New("内测构建来源不符")
	}
	for _, artifact := range artifacts.Artifacts {
		if artifact.Name != alphaArtifact || artifact.Expired {
			continue
		}
		expected := fmt.Sprintf("%s/repos/%s/actions/artifacts/%d/zip", u.cfg.githubAPI, upstreamRepository, artifact.ID)
		if artifact.ID == 0 || artifact.WorkflowRun.ID != run.ID || artifact.WorkflowRun.HeadSHA != run.HeadSHA ||
			artifact.WorkflowRun.HeadBranch != alphaBranch || artifact.WorkflowRun.RepositoryID != upstreamRepositoryID ||
			artifact.WorkflowRun.HeadRepositoryID != upstreamRepositoryID || artifact.ArchiveDownloadURL != expected {
			return build{}, errors.New("附件与官方开发分支的构建记录不符")
		}
		if artifact.Size <= 0 || artifact.Size >= maxReleaseArchive {
			return build{}, errors.New("内测包大小异常")
		}
		if err := validateDigest(artifact.Digest); err != nil {
			return build{}, err
		}
		return build{backup: backup, number: run.RunNumber, commit: run.HeadSHA, id: artifact.ID, size: artifact.Size, digest: artifact.Digest}, nil
	}
	return build{}, errors.New("该次构建的 macOS 运行库缺失或已过期")
}

func (u *updater) backupBuild() (build, error) {
	var snapshot struct {
		Run       workflowRun        `json:"run"`
		Artifacts []workflowArtifact `json:"artifacts"`
	}
	if err := json.Unmarshal(assets.VerifiedMacOSBuild, &snapshot); err != nil || len(snapshot.Artifacts) != 1 {
		return build{}, errors.New("内置备用构建清单损坏")
	}
	created, err := time.Parse(time.RFC3339, snapshot.Artifacts[0].CreatedAt)
	if err != nil {
		return build{}, errors.New("备用构建缺少有效发布时间")
	}
	expires, err := time.Parse(time.RFC3339, snapshot.Artifacts[0].ExpiresAt)
	if err != nil {
		return build{}, errors.New("备用构建缺少有效过期时间")
	}
	now := u.cfg.now()
	if now.Before(created) || !now.Before(expires) {
		return build{}, errors.New("备用构建已过期")
	}
	return u.parseBuild(snapshot.Run, artifactsResponse{Artifacts: snapshot.Artifacts}, true)
}

func (u *updater) fetchCandidate(c candidate, current store.Runtime, folder string) (string, *uint64, string, error) {
	coreZip := filepath.Join(folder, "core.zip")
	if c.release != nil {
		if err := u.fetchReleaseArchive(current, *c.release, coreZip); err != nil {
			return "", nil, "", err
		}
		return c.release.TagName, nil, coreZip, nil
	}
	outer := filepath.Join(folder, "artifact.zip")
	asset := releaseAsset{
		url:    fmt.Sprintf("%s/%s/actions/artifacts/%d.zip", u.cfg.nightlyBase, upstreamRepository, c.build.id),
		size:   c.build.size,
		digest: c.build.digest,
	}
	// Alpha patches reconstruct the entire Actions artifact, including the
	// outer ZIP. Its size and SHA-256 come from the trusted workflow, never
	// from the patch repository. The same extraction checks apply both ways.
	patched := false
	current.Core = current.OfficialCore()
	if current.CIRun != nil && *current.CIRun < c.build.number && u.coreReady(current) {
		tag := fmt.Sprintf("alpha-%d-%d", c.build.number, c.build.id)
		mirror := u.cfg.deltaBase + "/" + deltaRepository + "/releases/download/" + tag
		var err error
		patched, err = u.preferDelta(current, tag, mirror, tag+".zip", asset, outer)
		if err != nil {
			return "", nil, "", err
		}
	}
	if !patched {
		// nightly.link is already a relay. Avoid adding a second proxy.
		if err := u.download(asset.url, outer, asset.size, &asset.size); err != nil {
			return "", nil, "", err
		}
		if err := asset.verify(u.ctx, outer); err != nil {
			return "", nil, "", err
		}
	}
	version, err := u.extractAlphaRuntime(outer, coreZip, c.build.commit)
	if err != nil {
		return "", nil, "", err
	}
	run := c.build.number
	return version, &run, coreZip, nil
}

func (u *updater) extractAlphaRuntime(outer, dest, commit string) (string, error) {
	archive, err := zip.OpenReader(outer)
	if err != nil {
		return "", err
	}
	defer archive.Close()
	if len(archive.File) != 1 {
		return "", errors.New("内测构建应只包含一个运行库")
	}
	item := archive.File[0]
	if !safeArchiveName(item.Name) || path.Base(item.Name) != item.Name || item.FileInfo().Mode()&os.ModeType != 0 || item.UncompressedSize64 == 0 || item.UncompressedSize64 >= maxReleaseArchive {
		return "", errors.New("无效的运行库附件")
	}
	version, ok := strings.CutPrefix(item.Name, "MAA-")
	if ok {
		version, ok = strings.CutSuffix(version, "-macos-runtime-universal.zip")
	}
	if !ok {
		return "", errors.New("附件中没有 macOS 通用运行库")
	}
	if _, err := parseVersion(version); err != nil {
		return "", errors.New("内测运行库版本无效")
	}
	if left, hash, found := cutLast(version, "-g"); found && left != "" {
		if len(hash) < 7 || !strings.HasPrefix(commit, hash) {
			return "", errors.New("运行库版本与构建提交不符")
		}
	}
	reader, err := item.Open()
	if err != nil {
		return "", err
	}
	defer reader.Close()
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	written, copyErr := copyContext(u.ctx, f, io.LimitReader(reader, int64(item.UncompressedSize64)+1))
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil || written != int64(item.UncompressedSize64) {
		_ = os.Remove(dest)
		if copyErr != nil {
			return "", copyErr
		}
		if closeErr != nil {
			return "", closeErr
		}
		return "", errors.New("运行库附件不完整")
	}
	return version, nil
}

// semVersion implements the precedence subset needed by Maa release tags.
// Validation follows SemVer 2.0, while numeric identifiers are compared by
// length so even very large prerelease numbers are handled without overflow.
type semVersion struct {
	major uint64
	minor uint64
	patch uint64
	pre   []string
}

func parseVersion(tag string) (semVersion, error) {
	raw := strings.TrimPrefix(tag, "v")
	if raw == "" || strings.Count(raw, "+") > 1 {
		return semVersion{}, errors.New("版本号无效")
	}
	mainAndPre, build, hasBuild := strings.Cut(raw, "+")
	if hasBuild && !validIdentifiers(build, false) {
		return semVersion{}, errors.New("版本构建号无效")
	}
	main, pre, hasPre := strings.Cut(mainAndPre, "-")
	parts := strings.Split(main, ".")
	if len(parts) != 3 {
		return semVersion{}, errors.New("版本号无效")
	}
	numbers := make([]uint64, 3)
	for i, part := range parts {
		if !validNumeric(part) {
			return semVersion{}, errors.New("版本号无效")
		}
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return semVersion{}, errors.New("版本号超出范围")
		}
		numbers[i] = n
	}
	var identifiers []string
	if hasPre {
		if !validIdentifiers(pre, true) {
			return semVersion{}, errors.New("预发布版本无效")
		}
		identifiers = strings.Split(pre, ".")
	}
	return semVersion{major: numbers[0], minor: numbers[1], patch: numbers[2], pre: identifiers}, nil
}

func validNumeric(value string) bool {
	if value == "" || (len(value) > 1 && value[0] == '0') {
		return false
	}
	for _, c := range []byte(value) {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func validIdentifiers(value string, rejectLeadingZero bool) bool {
	if value == "" {
		return false
	}
	for _, id := range strings.Split(value, ".") {
		if id == "" {
			return false
		}
		numeric := true
		for _, c := range []byte(id) {
			if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '-') {
				return false
			}
			if c < '0' || c > '9' {
				numeric = false
			}
		}
		if rejectLeadingZero && numeric && len(id) > 1 && id[0] == '0' {
			return false
		}
	}
	return true
}

func compareVersions(a, b semVersion) int {
	for _, pair := range [][2]uint64{{a.major, b.major}, {a.minor, b.minor}, {a.patch, b.patch}} {
		if pair[0] < pair[1] {
			return -1
		}
		if pair[0] > pair[1] {
			return 1
		}
	}
	if len(a.pre) == 0 && len(b.pre) == 0 {
		return 0
	}
	if len(a.pre) == 0 {
		return 1
	}
	if len(b.pre) == 0 {
		return -1
	}
	for i := 0; i < len(a.pre) && i < len(b.pre); i++ {
		left, right := a.pre[i], b.pre[i]
		if left == right {
			continue
		}
		leftNumeric, rightNumeric := allDigits(left), allDigits(right)
		switch {
		case leftNumeric && rightNumeric:
			left = strings.TrimLeft(left, "0")
			right = strings.TrimLeft(right, "0")
			if len(left) != len(right) {
				if len(left) < len(right) {
					return -1
				}
				return 1
			}
		case leftNumeric:
			return -1
		case rightNumeric:
			return 1
		}
		if left < right {
			return -1
		}
		return 1
	}
	if len(a.pre) < len(b.pre) {
		return -1
	}
	if len(a.pre) > len(b.pre) {
		return 1
	}
	return 0
}

func allDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, c := range []byte(value) {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func cutLast(value, separator string) (string, string, bool) {
	index := strings.LastIndex(value, separator)
	if index < 0 {
		return value, "", false
	}
	return value[:index], value[index+len(separator):], true
}
