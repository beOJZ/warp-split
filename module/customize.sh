#!/system/bin/sh
SKIPUNZIP=0

DATA_DIR="/data/adb/warp_split"
for item in bin/warp-split-core bin/warp-split.sh module.prop service.sh webroot/app.js webroot/index.html webroot/style.css config/warp_split.conf; do
    [ -s "$MODPATH/$item" ] || abort "! 安装包缺少 $item，请重新下载完整 ZIP"
done
mkdir -p "$DATA_DIR/data" || abort "! 无法创建模块数据目录"

if [ ! -f "$DATA_DIR/warp_split.conf" ]; then
    cp -f "$MODPATH/config/warp_split.conf" "$DATA_DIR/warp_split.conf" || abort "! 初始化配置失败"
    ui_print "- 已初始化 v0.5.1 配置: $DATA_DIR/warp_split.conf"
else
    ui_print "- 保留已有配置: $DATA_DIR/warp_split.conf"
fi

# 安装或补充默认 GeoIP / GeoSite 数据库
for db in geoip.dat geosite.dat; do
    if [ -f "$MODPATH/data/$db" ] && [ ! -f "$DATA_DIR/data/$db" ]; then
        cp -f "$MODPATH/data/$db" "$DATA_DIR/data/$db"
        ui_print "- 已复制数据库: $db"
    fi
done

chmod 0755 "$MODPATH/service.sh"
chmod 0755 "$MODPATH/uninstall.sh"
chmod 0755 "$MODPATH/action.sh"
chmod 0755 "$MODPATH/bin/warp-split.sh"
[ -f "$MODPATH/bin/warp-split-core" ] && chmod 0755 "$MODPATH/bin/warp-split-core"
chmod 0644 "$DATA_DIR/warp_split.conf"

if [ ! -x "$MODPATH/bin/warp-split-core" ]; then
    abort "! 无法设置核心执行权限"
fi

ui_print "- WARP Split v0.5.1 安装完成，重启后生效"
