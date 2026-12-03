#!/usr/bin/env bash
# Manual acceptance test for an already running Arch system service.
set -euo pipefail

usage() {
    cat <<'HELP'
用法
  scripts/test-systemd.sh [--sbm PATH] --unit NAME.service [--run] -- PROBE [ARG...]

默认仅检查 SBM 绑定、systemd 状态和代理请求。--run 会短暂停止该服务。
PROBE 由当前用户执行，必须通过目标代理发起请求，并以退出码表示成功与否。
例如（请替换端口和 URL）
  scripts/test-systemd.sh --sbm ./dist/sbm --unit sing-box.service -- \
    curl --disable --noproxy '' --proxy socks5h://127.0.0.1:1080 \
    --fail --silent --show-error --output /dev/null https://example.com/
HELP
}

die() { printf '%s\n' "$*" >&2; exit 1; }

run=false
sbm=sbm
unit=
while (($#)); do
    case "$1" in
        --help|-h) usage; exit 0 ;;
        --run) run=true; shift ;;
        --sbm|--unit)
            (($# >= 2)) || die "$1 需要参数"
            if [[ $1 == --sbm ]]; then sbm=$2; else unit=$2; fi
            shift 2 ;;
        --) shift; break ;;
        *) die "未知参数 $1，请查看 --help" ;;
    esac
done
[[ $unit =~ ^[a-zA-Z0-9_][a-zA-Z0-9_@.:-]*\.service$ && $unit != *@.service ]] ||
    die "请用 --unit 指定一个具体的系统服务"
(($#)) || die "请在 -- 后提供已知可用的代理探测命令"
probe=("$@")
sbm=$(command -v -- "$sbm") || die "找不到 SBM，请用 --sbm 指定"
sbm=$(realpath -- "$sbm")
command -v jq >/dev/null || die "预检需要 jq"
ctl=(systemctl --system --no-pager --no-ask-password)
check_proxy() { timeout --foreground -k 1s 5s "${probe[@]}"; }
check_target() {
    "$sbm" sing-box status --json | jq -e --arg unit "$unit" \
        '.target.kind == "systemd" and .target.scope == "system" and
         .target.unit == $unit and .state == "running" and .pid > 0' >/dev/null
}
healthy() {
    local attempt
    for attempt in 1 2 3; do
        if "${ctl[@]}" is-active --quiet -- "$unit" && check_proxy; then return 0; fi
        sleep 1
    done
    return 1
}

check_target || die "SBM 的当前绑定与指定的运行目标不符"
"${ctl[@]}" is-active --quiet -- "$unit" || die "原服务未运行"
check_proxy || die "代理基线请求失败，已结束预检"
printf '预检通过  %s · 服务运行中，代理请求成功\n' "$unit"
"$run" || exit 0
((EUID != 0)) || die "请以日常使用 SBM 的用户运行；脚本会单独授权恢复任务"

# Pin the verified target in a temporary user binding so a concurrent rebind
# in another terminal cannot redirect this test to another unit.
scratch=$(mktemp -d)
recovery="sbm-recover-$(cat /proc/sys/kernel/random/uuid)"
timer="$recovery.timer"
armed=false
needs_restore=false
cancel_timer() { sudo -n /usr/bin/systemctl --system stop -- "$timer"; }
finish() {
    local rc=$?
    trap - EXIT
    trap '' HUP INT TERM
    if "$needs_restore"; then
        printf '正在通过 systemd 原生恢复 %s …\n' "$unit" >&2
        if timeout -k 1s 12s sudo -n /usr/bin/systemctl --system start -- "$unit" && healthy; then
            printf '原服务和代理请求已恢复；本次 SBM 启停测试未通过。\n' >&2
            needs_restore=false
        else
            printf '尚未确认恢复；保留定时任务 %s。可在本机运行 sudo systemctl start %s\n' "$timer" "$unit" >&2
        fi
    fi
    if "$armed" && ! "$needs_restore"; then
        cancel_timer || { printf '未能撤销恢复定时器 %s\n' "$timer" >&2; rc=1; }
    fi
    rm -rf -- "$scratch"
    exit "$rc"
}
trap finish EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
bound=(env "XDG_CONFIG_HOME=$scratch/config" "XDG_STATE_HOME=$scratch/state" "$sbm")
mkdir -p "$scratch/config/sbm"
"$sbm" sing-box status --json | jq -e --arg unit "$unit" '.target | select(.kind=="systemd" and .scope=="system" and .unit==$unit)' > "$scratch/config/sbm/binding.json" || die "绑定在预检后发生了变化"
sudo -v
# Only the fixed systemctl executable runs as root. The probe and SBM always
# run as the invoking user. The timer survives loss of this shell or terminal.
sudo -n /usr/bin/systemd-run --system --unit="$recovery" --on-active=90s \
    --timer-property=AccuracySec=1s /usr/bin/systemctl --system start -- "$unit"
armed=true
timer_waiting() { [[ $("${ctl[@]}" show -p SubState --value -- "$timer") == waiting ]]; }
timer_waiting || die "独立恢复任务未就绪"
"${ctl[@]}" is-active --quiet -- "$unit" || die "原服务状态在预检后发生了变化"
printf '已安排恢复  %s · 90 秒后启动 %s\n' "$timer" "$unit"

needs_restore=true
timeout --foreground -k 2s 15s "${bound[@]}" sing-box stop
[[ $("${ctl[@]}" show -p ActiveState --value -- "$unit") == inactive ]] ||
    die "systemd 未确认服务已停止"
timer_waiting || die "独立恢复任务已触发，无法将恢复归功于 SBM"
timeout --foreground -k 2s 15s "${bound[@]}" sing-box start
healthy || die "SBM 启动后代理探测仍然失败"
timer_waiting || die "服务已恢复，但独立定时器已触发"
needs_restore=false
cancel_timer || die "代理已恢复，但未能撤销定时器 $timer"
armed=false
printf '实测通过  %s · SBM 完成启停，代理请求已恢复\n' "$unit"
