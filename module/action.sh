#!/system/bin/sh
MODDIR="${0%/*}"
/system/bin/sh "$MODDIR/bin/warp-split.sh" reload
/system/bin/sh "$MODDIR/bin/warp-split.sh" status
