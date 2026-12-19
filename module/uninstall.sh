#!/system/bin/sh
MODDIR="${0%/*}"
DATA_DIR="/data/adb/warp_split"

if [ -x "$MODDIR/bin/warp-split.sh" ]; then
    /system/bin/sh "$MODDIR/bin/warp-split.sh" stop
fi

rm -rf "$DATA_DIR"
