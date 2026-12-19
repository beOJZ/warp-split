#!/system/bin/sh
MODDIR="${0%/*}"

while [ "$(getprop sys.boot_completed)" != "1" ]; do
    sleep 2
done
sleep 5

nohup /system/bin/sh "$MODDIR/bin/warp-split.sh" daemon >/dev/null 2>&1 &
