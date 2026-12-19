// Package selfupdate 是面板自己的更新（6.5）：检查新版本、在 install.sh 装的 systemd 部署里下载并换上新的二进制，
// 新版本没能确认启动成功时回到旧版本。机制见 docs/plans/phase-6-extras.md 的 6.5 与 launch.go。
package selfupdate

import (
	"fmt"
	"strings"
)

// Deploy 是面板的部署方式，决定能不能一键更新。
type Deploy string

const (
	DeployDocker  Deploy = "docker"  // 只提示宿主机上的命令（DockerCommand）
	DeploySystemd Deploy = "systemd" // install.sh 装的 systemd 服务：可以一键更新
	DeployOther   Deploy = "other"   // 手动运行、开发机：只提示
)

// DockerCommand 是 Docker 部署下更新面板的命令。仓库自带的 compose.yaml 从源码构建镜像（image 是 cantabox:local），
// 所以是拉代码再重建；改用发布的镜像的，前端另外说明用 docker compose pull。
const DockerCommand = "git pull && docker compose up -d --build"

const (
	envDeploy     = "PANEL_DEPLOY"  // 镜像里是 docker，install.sh 的 unit 里是 systemd
	envInvocation = "INVOCATION_ID" // systemd 给每次启动的服务设置的
)

// DetectDeploy 判断部署方式。认显式的环境变量，而不是猜：镜像与 unit 都写了它。
// systemd 还要求 INVOCATION_ID：确实是 systemd 拉起的，unit 的 Restart=on-failure 才会在新版本崩溃后把进程拉回来、触发回滚；
// 有人照着 env 文件手动运行时不算。没有这个变量的旧镜像靠 /.dockerenv 认出 Docker。
func DetectDeploy(getenv func(string) string, exists func(string) bool) Deploy {
	switch getenv(envDeploy) {
	case string(DeployDocker):
		return DeployDocker
	case string(DeploySystemd):
		if getenv(envInvocation) != "" {
			return DeploySystemd
		}
		return DeployOther
	}
	if exists("/.dockerenv") {
		return DeployDocker
	}
	return DeployOther
}

// VersionLine 是 `cantabox version` 的输出。更新时运行新二进制的 version，按这个格式认出它的版本号。
func VersionLine(version, goos, goarch string) string {
	return fmt.Sprintf("cantabox %s (%s/%s)", version, goos, goarch)
}

// parseVersionLine 从 version 的输出里取出版本号；不像面板的输出时返回空串。
func parseVersionLine(out string) string {
	line, _, _ := strings.Cut(out, "\n")
	f := strings.Fields(line)
	if len(f) < 2 || f[0] != "cantabox" {
		return ""
	}
	return f[1]
}
