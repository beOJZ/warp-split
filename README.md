# WARP Split for Cloudflare One (v0.5.1)

作者 **子初**

## v0.5.1 启动修正版（versionCode 52）

修复管理接口把 pid 放在 JSON 最后一项时，守护进程误判启动失败、循环重启核心的问题。此问题会使设备持续使用全局隧道，流量统计反复归零。修正版保留 v0.5.1 核心和配置，仅修改就绪检测。旧包 versionCode 为 51。

## v0.5.1 更新

- 保留 QUIC。IPv4 和 IPv6 的透明 UDP 回包套接字现在也接收后续客户端数据，复用该会话的同一个上游。任一方向活动都会刷新时间。双向空闲满 60 秒后，在下一轮 10 秒扫描中回收。
- 概览显示活跃会话、双栈分布、上行和下行包数、经回包端口接收并转发的包数、空闲回收、本地丢包与错误。错误包含建连、读写失败等。仅统计核心可确认的丢包，无法据此判断隧道端到端丢包率。重置统计会保留活跃会话。
- 设置 → 浏览器连接 → Chrome 兼容模式默认关闭。启用后仅拒绝 Chrome 稳定版被分流接管的 UDP 443，供网页异常时尝试 TCP 回退。停用、切换全局模式或离开 Cloudflare One 时撤销规则。
- 升级请直接覆盖安装完整 ZIP 并重启，保留配置、规则库和 DNS 记忆。启动时校验进程归属，处理旧守护进程和已替换的核心文件，检查管理接口返回的 PID 和版本后再接管流量。若其他应用占用端口，不会按端口结束进程。
- 验证时先关闭兼容模式，在 Chrome 新标签页打开 YouTube，检查首页、缩略图和视频播放，再对照概览的 UDP 收发。UDP 计数覆盖所有应用，不能单独证明 Chrome 已协商 HTTP/3。

## 自适应 DNS

在 WebUI 的「设置 → DNS 管理」中，分别为大陆直连和 Zero Trust 隧道选择模式。初始地址仍为原来的两组。升级时，未配置模式的自定义列表保留手动顺序。勾选预设或编辑地址后点「保存并应用设置」，保存会同时应用自定义域名。每组最多 16 个不同的地址，支持 IP、IP:端口、[IPv6]:端口。默认端口 53。

- 自动选优以 25% 权重更新延迟移动平均，以 20% 权重更新近期失败率。按延迟和失败惩罚排序。首选响应较慢时，在 90 至 550 毫秒后向同组再发一个请求，最多同时等待两个地址。普通查询不广播给整组。连续失败三次后冷却 60 秒。若全组冷却，仅在本组内尝试恢复。NXDOMAIN 作为正常否定结果处理。
- 手动指定按填写顺序尝试，不做自动测速或延迟并发。填写一个地址即可固定。主动点「重新测速」会测试两组已保存的全部地址，不改变手动顺序。
- 启用分流且路由就绪后，自动组用 www.baidu.com（直连）与 www.cloudflare.com（隧道）进行测试。此后由实际查询更新统计。超过 10 分钟后有新查询才重新测速，冷却期满也等新流量触发复测。空闲时不定时唤醒测速。测速衡量当前网络路径的 DNS 响应，无法证明上游身份，也不能保证 CDN 下载最快。
- 每个数据订阅和可识别的 Wi-Fi 独立记录两组的成功、失败、延迟与冷却状态，存放在 /data/adb/warp_split/dns-memory/。以订阅 ID 或 Wi-Fi 名称的摘要区分，不记录访问域名、号码或明文 Wi-Fi 名称。同名 Wi-Fi 会共享历史，无法识别时仅保留会话状态。超过 7 天的样本在下次加载时忽略。
- 服务商预设不会自行加入当前配置。Quad9 和 AdGuard 的过滤型预设需要主动选择。全局模式和待机时不启动分流 DNS。
- 诊断命令支持 dns-status、dns-test。安装请覆盖刷入完整 ZIP 后重启，配套更新 Go 核心、Shell 和 WebUI。


在保留官方 **Cloudflare One (Zero Trust / MASQUE)** 客户端的前提下，通过 KernelSU + Linux `TPROXY` + 零依赖 Go 分流引擎实现 **GeoIP / GeoSite 域名与 IP 透明分流**及**国内外分流 DNS**，同时保留 Google Play 商店原生隧道修复。

WebUI 采用 Material 3 Expressive 风格，支持 KernelSU 边到边显示、横竖屏安全区、系统动态强调色和减少动画。管理器未提供边到边接口时保留原生边距，系统颜色不可用时使用内置配色。

## v0.5.1 管理与统计

- 通过 KernelSU 覆盖安装后重启。WebUI、Shell 和核心需要一起升级。原有分流设置与规则库会保留。
- 管理通道仅使用 /data/adb/warp_split/run/core.sock（目录 0700，套接字 0600）。WebUI 经 ksu.exec 调用模块脚本和 Go 客户端。没有管理用 TCP 监听或 HTTP 回退。DNS 与 TPROXY 仍需各自的监听端口。
- 在“绕过中国大陆”模式下，修改 DNS、自定义域名、访问记录设置或更新 Geo 数据库，无须重启核心。新策略作用于新连接，既有 TCP 连接与 UDP 会话按原路径结束。热加载失败保留内存中的旧规则。切换模式、物理出口或 VPN 仍由守护进程重新配置系统路由。
- 访问记录默认开启，仅在内存中保留最近 40 条，记录页显示最近 20 条。关闭后立即清除记录，仍保留分流需要的 DNS 映射，可在概览单独清空。重置统计不影响当前连接、缓存和历史记录。
- 在概览页每两秒采样已成功转发的 TCP 和 UDP 双向负载字节。速率和累计值只覆盖核心经手的连接，不含系统直连、DNS 查询、隧道封装、原生 Play 路由及全局模式流量。内存为进程 RSS。重启核心后累计值重新开始。
- 页面隐藏时停止定时查询。只有记录页请求详细访问记录。默认 SIM 卡通过订阅与卡槽映射识别，运营商及网络制式取自系统属性，系统未提供时显示未知。Wi-Fi 下仍可查看默认数据卡。
- Root 诊断命令可使用 sh /data/adb/modules/warp_split/bin/warp-split.sh，参数可选 summary、status、sample、records、clear-cache、clear-logs、reset-stats 和 reload-geo。status 与 records 含访问明细，分享前请脱敏。

## v0.5.1 启用条件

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
由于 v0.5.1 包含需要交叉编译的 `arm64` Go 引擎及体积约 15MB 的 Geo 数据库，**请直接推送到 GitHub 自动构建**：
1. 解压本仓库并推送到你的 GitHub 仓库 `main` 分支：
   ```bash
   git init
   git add .
   git commit -m "feat: release WARP Split v0.5.1 with GeoIP/GeoSite TPROXY & Split DNS"
   git branch -M main
   git remote add origin <你的仓库地址>
   git push -u origin main
   ```
2. 打开 GitHub 仓库的 **Actions** 页签，等待工作流自动完成 Go 单元测试、交叉编译 `warp-split-core (arm64)`、下载最新 `geoip.dat` / `geosite.dat` 并打包。
3. 下载 Artifact 中的 `warp-split-v0.5.1.zip`（或推送 `git tag v0.5.1 && git push origin v0.5.1` 从 Releases 下载），在 KernelSU Manager 刷入并重启。

## 使用建议
- 建议在手机系统设置中将 **私人 DNS** 设为“关闭”或“自动”，以便让 Split DNS 接管全部域名解析，让国内应用拿到最优国内 CDN 节点。
