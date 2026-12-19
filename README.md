# WARP Split for Cloudflare One (v0.2.0)

在保留官方 **Cloudflare One (Zero Trust / MASQUE)** 客户端的前提下，通过 KernelSU + Linux `TPROXY` + 零依赖 Go 分流引擎实现 **GeoIP / GeoSite 域名与 IP 透明分流**及**国内外分流 DNS**，同时保留 Google Play 商店原生隧道修复。

## v0.2.0 核心特性
- **双模式一键切换**：
  - **绕过大陆 (`bypass_cn`)**：内置 `geoip.dat` + `geosite.dat`（CN / Private）+ TLS SNI / HTTP Host 域名嗅探；国内域名经大陆 DNS（默认 `223.5.5.5`）解析并直连物理网卡，国外域名经 Cloudflare DNS（默认 `1.1.1.1`）解析并走 `tun0` 隧道。
  - **全局 Zero Trust (`global`)**：自动停用 TPROXY 与分流 DNS，回落为官方 Cloudflare One 原生零开销直通。
- **Google Play 商店修复保持不变**：通过 `pref 10000` UID 策略路由始终将 `com.android.vending` 拉回 `tun0`，且不经 TPROXY 干扰。
- **动态路由与防断网保护**：自动追踪 `tun0` 与 Wi-Fi/5G 路由表切换；VPN 断开或核心未就绪时自动清理所有 `iptables` 拦截规则，确保手机不会断网。
- **KernelSU WebUI**：支持模式切换、DNS 与自定义域名编辑、在线更新 Geo 数据库及查看实时分流命中记录。

## 构建可刷入模块 ZIP（推荐 GitHub Actions）
由于 v0.2.0 包含需要交叉编译的 `arm64` Go 引擎及体积约 15MB 的 Geo 数据库，**请直接推送到 GitHub 自动构建**：
1. 解压本仓库并推送到你的 GitHub 仓库 `main` 分支：
   ```bash
   git init
   git add .
   git commit -m "feat: release WARP Split v0.2.0 with GeoIP/GeoSite TPROXY & Split DNS"
   git branch -M main
   git remote add origin <你的仓库地址>
   git push -u origin main
   ```
2. 打开 GitHub 仓库的 **Actions** 页签，等待工作流自动完成 Go 单元测试、交叉编译 `warp-split-core (arm64)`、下载最新 `geoip.dat` / `geosite.dat` 并打包。
3. 下载 Artifact 中的 `warp-split-v0.2.0.zip`（或推送 `git tag v0.2.0 && git push origin v0.2.0` 从 Releases 下载），在 KernelSU Manager 刷入并重启。

## 使用建议
- 建议在手机系统设置中将 **私人 DNS** 设为“关闭”或“自动”，以便让 Split DNS 接管全部域名解析，让国内应用拿到最优国内 CDN 节点。
