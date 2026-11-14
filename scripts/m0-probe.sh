#!/bin/bash
# M0 host probe for Workshop Spawner (v2). Run ON THE HOST, not inside a workshop.
# Read-only: inspects workshopd, LXD and the build toolchain. Uses sudo for LXD.
set -u

section() { printf '\n=== %s ===\n' "$1"; }

section "workshop snap"
snap list workshop 2>/dev/null || echo "workshop snap not installed"
systemctl is-active snap.workshop.workshopd.service 2>/dev/null || true

section "workshopd socket discovery"
SOCKET=""
for cand in \
  /var/snap/workshop/common/workshop/workshop.socket \
  /var/lib/workshop/workshop.socket; do
  if [ -S "$cand" ]; then SOCKET="$cand"; break; fi
done
if [ -z "$SOCKET" ]; then
  echo "no socket at known candidates; systemd socket unit says:"
  systemctl cat snap.workshop.workshopd.unix.socket 2>/dev/null | grep -i listen || true
  SOCKET=$(systemctl show snap.workshop.workshopd.unix.socket -p Listen --value 2>/dev/null | awk '{print $1}')
fi
if [ -n "$SOCKET" ] && [ -S "$SOCKET" ]; then
  echo "using socket: $SOCKET"
  ls -l "$SOCKET"
  echo "-- system-info:"
  curl -s --unix-socket "$SOCKET" http://localhost/v1/system-info; echo
  echo "-- projects:"
  PROJECTS_JSON=$(curl -s --unix-socket "$SOCKET" http://localhost/v1/projects)
  echo "$PROJECTS_JSON" | python3 -m json.tool
  echo "-- workshops per project:"
  for pid in $(echo "$PROJECTS_JSON" | python3 -c 'import json,sys; [print(p["id"]) for p in json.load(sys.stdin)["result"]]' 2>/dev/null); do
    echo "project $pid:"
    curl -s --unix-socket "$SOCKET" "http://localhost/v1/projects/$pid/workshops?state=available" | python3 -m json.tool
  done
else
  echo "FAILED to locate workshopd socket"
fi

section "LXD projects"
LXD_SOCKET=/var/snap/lxd/common/lxd/unix.socket
if [ ! -S "$LXD_SOCKET" ]; then
  echo "LXD socket missing at $LXD_SOCKET"
else
  PROJECTS=$(sudo curl -s --unix-socket "$LXD_SOCKET" http://localhost/1.0/projects \
    | python3 -c 'import json,sys; d=json.load(sys.stdin); print(" ".join(u.rsplit("/",1)[1] for u in d.get("metadata",[])))' 2>/dev/null)
  if [ -z "$PROJECTS" ]; then
    echo "raw /1.0/projects response:"
    sudo curl -s --unix-socket "$LXD_SOCKET" http://localhost/1.0/projects; echo
    PROJECTS="default"
  fi
  echo "projects: $PROJECTS"
  for proj in $PROJECTS; do
    section "LXD instances in project '$proj' (naming + user.* config)"
    sudo curl -s --unix-socket "$LXD_SOCKET" "http://localhost/1.0/instances?recursion=1&project=$proj" \
      | python3 -c '
import json,sys
d = json.load(sys.stdin)
if d.get("type") == "error":
    print("LXD error:", d.get("error")); sys.exit()
meta = d.get("metadata", [])
if not meta: print("(no instances)")
for i in meta:
    print(i["name"], "|", i["status"], "| created:", i.get("created_at"), "| last_used:", i.get("last_used_at"))
    for k, v in sorted(i.get("config", {}).items()):
        if k.startswith("user."):
            print("   ", k, "=", v)
'
  done
fi

section "opencode inside a workshop (pick one instance name above)"
echo "Run manually, replacing <instance> (add --project <proj> if not default):"
echo "  sudo lxc exec <instance> -- /var/lib/workshop/sdk/opencode/bin/opencode --version"
echo "  sudo lxc exec <instance> -- /var/lib/workshop/sdk/opencode/bin/opencode upgrade --help"

section "central config dir"
ls -la ~/.config/opencode-workshop 2>/dev/null || echo "no ~/.config/opencode-workshop yet"
if [ -f ~/.config/opencode-workshop/opencode.json ]; then
  echo "-- opencode.json (api keys redacted):"
  python3 -c '
import json,re
raw = open("'"$HOME"'/.config/opencode-workshop/opencode.json").read()
raw = re.sub(r"(\"apiKey\"\s*:\s*\")[^\"]+", r"\1***", raw)
print(raw)
' 2>/dev/null || echo "(not valid JSON)"
fi

section "build toolchain"
command -v snapcraft && snapcraft version || echo "snapcraft not installed (sudo snap install snapcraft --classic)"

section "done"
echo "If all sections look sane, build and install:"
echo "  cd <spawner-source> && snapcraft pack"
echo "  sudo snap install --classic --dangerous ./workshop-spawner_0.1.0_amd64.snap"
echo "  sudo snap set workshop-spawner user=\$USER"
echo "  sudo snap restart workshop-spawner"
echo "  open http://127.0.0.1:8484"
echo "If workshops live in a non-default LXD project, also:"
echo "  sudo snap set workshop-spawner lxd-project=<project-name>"
