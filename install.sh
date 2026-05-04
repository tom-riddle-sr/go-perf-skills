#!/usr/bin/env bash
# install.sh — 把 skills/ 底下的 skill 複製到目前目錄的 .claude/skills/
#
# 用法:
#   ./install.sh                # 安裝全部
#   ./install.sh go-perf-audit  # 只裝指定的
#   TARGET=/path/to/proj ./install.sh   # 指定目標目錄(預設 $PWD)

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SKILLS_DIR="$SCRIPT_DIR/skills"
TARGET="${TARGET:-$PWD}"
DEST="$TARGET/.claude/skills"

if [[ ! -d "$SKILLS_DIR" ]]; then
  echo "錯誤:找不到 $SKILLS_DIR" >&2
  exit 1
fi

mkdir -p "$DEST"

# 決定要安裝哪些 skill
if [[ $# -gt 0 ]]; then
  SKILLS=("$@")
else
  SKILLS=()
  for d in "$SKILLS_DIR"/*/; do
    name="$(basename "$d")"
    # 跳過底線開頭的(_template 之類)
    [[ "$name" == _* ]] && continue
    SKILLS+=("$name")
  done
fi

for name in "${SKILLS[@]}"; do
  src="$SKILLS_DIR/$name"
  dst="$DEST/$name"

  if [[ ! -d "$src" ]]; then
    echo "✗ $name — 來源不存在,跳過"
    continue
  fi

  if [[ -d "$dst" ]]; then
    read -r -p "目標已存在 $dst,要覆蓋嗎? [y/N] " ans
    if [[ ! "$ans" =~ ^[Yy]$ ]]; then
      echo "↷ $name — 跳過"
      continue
    fi
    rm -rf "$dst"
  fi

  cp -r "$src" "$dst"
  echo "✓ $name → $dst"
done

echo ""
echo "完成。在專案內跟 Claude Code 說「用 <skill-name> ...」即可觸發。"
