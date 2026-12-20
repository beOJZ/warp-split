# WARP Split for Cloudflare One (v0.3.1)

在保留官方 **Cloudflare One (Zero Trust / MASQUE)** 客户端的前提下，通过 KernelSU + Linux `TPROXY` + 零依赖 Go 分流引擎实现 **GeoIP / GeoSite 域名与 IP 透明分流**及**国内外分流 DNS**，同时保留 Google Play 商店原生隧道修复。

WebUI 采用 Material 3 Expressive 风格，支持 KernelSU 边到边显示、横竖屏安全区、系统动态强调色和减少动画。管理器未提供边到边接口时保留原生边距，系统颜色不可用时使用内置配色。

## v0.3.1 启用条件

仅当 Android 报告唯一已连接的 VPN 为官方 Cloudflare One（com.cloudflare.cloudflareoneagent），且包名、所有者 UID、接口和默认路由都匹配时，才启用分流和商店修复。其他 VPN 即使也使用 tun0 也不会触发。断开、切换或无法确认归属时，守护进程在下一轮检查撤销本模块的规则并停止核心。默认轮询间隔为 3 秒，切换有短暂延迟。多 VPN 并存或系统未提供所需字段时保持待机。

使用内核 flock 文件锁，进程退出后自动释放。operation.lock 文件存在是正常现象。升级后请重启，旧版空 .lock 目录会自动清理。规则清单按本次开机记录，不再按优先级批量删除或清空整张路由表。

## 双卡和规则更新

- 直连出口跟随 Android 当前默认物理网络。使用移动数据时，模块会核对默认数据订阅与网络的 SubscriptionIds。切卡过程中两者不一致时暂停分流，待网络稳定后自动恢复。连接 Wi-Fi 时优先采用系统选中的 Wi-Fi。
- 打开 WebUI 的规则库页面可查看 GeoIP、GeoSite 各自的上游更新时间和本地状态。首次打开或上次检查超过 6 小时会自动检查，也可手动检查。升级安装保留本地规则库，点击更新后只下载 SHA-256 不一致的文件。
- 更新在后台执行。页面显示下载字节进度、校验结果和完成提示，系统通知由 Android Shell 发布，显示情况取决于系统通知权限。检查和下载需要系统 curl 能访问 GitHub。
- 构建脚本从 module.prop 注入 Go 核心版本。使用 bin/warp-split-core -version 可独立核对版本。

## 核心特性
- **双模式一键切换**：
  - **绕过大陆 (`bypass_cn`)**：内置 `geoip.dat` + `geosite.dat`（CN / Private）+ TLS SNI / HTTP Host 域名嗅探；国内域名经大陆 DNS（默认 `223.5.5.5`）解析并直连物理网卡，国外域名经 Cloudflare DNS（默认 `1.1.1.1`）解析并走 `tun0` 隧道。
  - **全局 Zero Trust (`global`)**：自动停用 TPROXY 与分流 DNS，回落为官方 Cloudflare One 原生零开销直通。
- **Google Play 商店修复保持不变**：通过 `pref 10000` UID 策略路由在 Cloudflare One 连接时将 `com.android.vending` 拉回 `tun0`，且不经 TPROXY 干扰。
- **动态路由与防断网保护**：自动追踪 `tun0` 与 Wi-Fi/5G 路由表切换；VPN 断开或核心未就绪时自动清理所有 `iptables` 拦截规则，确保手机不会断网。
- **KernelSU WebUI**：支持模式切换、DNS 与自定义域名编辑、在线更新 Geo 数据库及查看实时分流命中记录。

## 构建可刷入模块 ZIP（推荐 GitHub Actions）
由于 v0.3.1 包含需要交叉编译的 `arm64` Go 引擎及体积约 15MB 的 Geo 数据库，**请直接推送到 GitHub 自动构建**：
1. 解压本仓库并推送到你的 GitHub 仓库 `main` 分支：
   ```bash
   git init
   git add .
   git commit -m "feat: release WARP Split v0.3.1 with GeoIP/GeoSite TPROXY & Split DNS"
   git branch -M main
   git remote add origin <你的仓库地址>
   git push -u origin main
   ```
2. 打开 GitHub 仓库的 **Actions** 页签，等待工作流自动完成 Go 单元测试、交叉编译 `warp-split-core (arm64)`、下载最新 `geoip.dat` / `geosite.dat` 并打包。
3. 下载 Artifact 中的 `warp-split-v0.3.1.zip`（或推送 `git tag v0.3.1 && git push origin v0.3.1` 从 Releases 下载），在 KernelSU Manager 刷入并重启。

## 使用建议
- 建议在手机系统设置中将 **私人 DNS** 设为“关闭”或“自动”，以便让 Split DNS 接管全部域名解析，让国内应用拿到最优国内 CDN 节点。
