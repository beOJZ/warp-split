#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")" && pwd)"
CORE_DIR="$ROOT_DIR/core"
MOD_DIR="$ROOT_DIR/module"
DIST_DIR="$ROOT_DIR/dist"

VERSION="$(grep '^version=' "$MOD_DIR/module.prop" | cut -d'=' -f2 | tr -d '\r')"
OUT_ZIP="$DIST_DIR/warp-split-${VERSION}.zip"

echo "[1/4] 运行 Go 单元测试并交叉编译 linux/arm64..."
(
  cd "$CORE_DIR"
  go test ./...
  CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o "$MOD_DIR/bin/warp-split-core" ./cmd/warp-split-core
)

echo "[2/4] 检查 GeoIP / GeoSite 数据库..."
mkdir -p "$MOD_DIR/data"
if [ ! -f "$MOD_DIR/data/geoip.dat" ]; then
  curl -fsSL -o "$MOD_DIR/data/geoip.dat" https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/geoip.dat
fi
if [ ! -f "$MOD_DIR/data/geosite.dat" ]; then
  curl -fsSL -o "$MOD_DIR/data/geosite.dat" https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/geosite.dat
fi

echo "[3/4] 校验脚本换行符与语法..."
find "$MOD_DIR" -type f \( -name "*.sh" -o -name "*.conf" -o -name "module.prop" \) -exec sed -i.bak 's/\r$//' {} +
find "$MOD_DIR" -type f -name "*.bak" -delete
sh -n "$MOD_DIR/customize.sh" "$MOD_DIR/service.sh" "$MOD_DIR/action.sh" "$MOD_DIR/uninstall.sh" "$MOD_DIR/bin/warp-split.sh"

echo "[4/4] 打包 KernelSU 模块 ZIP..."
mkdir -p "$DIST_DIR"
rm -f "$OUT_ZIP"
chmod +x "$MOD_DIR/customize.sh" "$MOD_DIR/service.sh" "$MOD_DIR/action.sh" "$MOD_DIR/uninstall.sh" "$MOD_DIR/bin/warp-split.sh" "$MOD_DIR/bin/warp-split-core"
(cd "$MOD_DIR" && zip -r9 "$OUT_ZIP" .)

echo "构建完成: $OUT_ZIP"
