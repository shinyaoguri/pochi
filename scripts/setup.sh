#!/bin/sh
{ # 全体を 1 つの { } で包む。途中までしか届かなかったファイルは構文エラーになり、何も動かさない (#176)
# pochi の無い Mac で最初に打つ取得用スクリプト (docs/decisions/0039・#138)。リリースに setup.sh として添付する。
#
#   curl -fsSL -o pochi-setup.sh https://github.com/shinyaoguri/pochi/releases/latest/download/setup.sh && sh pochi-setup.sh --org <org>
#
# このスクリプトと同じリリースの配布物 (pochi-macos-arm64.tar.gz) と SHA256SUMS を取って照合し、展開した pochi で
# `sudo ./pochi setup <引数>` を行う。引数はそのまま pochi setup に渡す (意味は pochi setup --help)。
# --version を渡さなければ、このスクリプトの版を --version として足す (古い版の setup.sh で、最新の版へ引き継がないように)。
#
# ここにあるのは雛形で、version の値は scripts/build-release.sh がリリースの版に置き換える。
# チェックサムは同じ配布元から取るので、転送の破損や取り違えは防げるが、リリースそのものの差し替えは防げない (ADR-0039 の限界)。
set -eu

version='@POCHI_VERSION@'
# 対応する macOS の下限。scripts/build-release.sh の -mmacosx-version-min・verify-release.sh・導入ガイドと一致させる (テストが確かめる)
min_macos=13.0
archive='pochi-macos-arm64.tar.gz'
sums=SHA256SUMS

fail() {
  echo "setup.sh: $*" >&2
  exit 1
}

# 何かを取る前に、対象の Mac かを確かめる (docs/decisions/0037)
check_platform() {
  os=$(uname -s)
  if [ "$os" != Darwin ]; then
    fail "macOS でだけ使えます (この OS は $os)。何も置いていません"
  fi
  if [ "$(uname -m)" != arm64 ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" != 1 ]; then
    # Rosetta の端末では uname -m が x86_64 になるが、hw.optional.arm64 は 1 で、arm64 の pochi は動く
    fail "Apple シリコン (M1 以上) の Mac でだけ使えます。Intel の Mac は対象にしていません。何も置いていません"
  fi
  check_macos_version
}

# 古い macOS では pochi が起動できないので、取る前に版を確かめる (#183)。
# SYSTEM_VERSION_COMPAT=1 の環境では、macOS 11 以降でも 10.16 と答えるので外す
check_macos_version() {
  min_major=${min_macos%%.*}
  min_minor=${min_macos#*.}
  need="macOS $min_major"
  [ "$min_minor" = 0 ] || need="macOS $min_macos"
  current=$(SYSTEM_VERSION_COMPAT=0 sw_vers -productVersion 2>/dev/null || true)
  case $current in
    [0-9]* ) ;;
    *) current= ;;
  esac
  case $current in
    '' | *[!0-9.]* | *..* | *.) fail "macOS の版を確かめられませんでした (sw_vers -productVersion)。$need 以上が要ります。アップルメニューの「このMacについて」で版を確かめ、それより古ければ macOS を更新してください。新しければ、導入ガイドの「配布物を取る」の手順で入れてください。何も置いていません" ;;
  esac
  major=${current%%.*}
  rest=${current#"$major"}
  rest=${rest#.}
  minor=${rest%%.*}
  minor=${minor:-0}
  if [ "$major" -lt "$min_major" ] || { [ "$major" -eq "$min_major" ] && [ "$minor" -lt "$min_minor" ]; }; then
    fail "macOS $current では使えません。$need 以上が要ります。macOS を更新するか、$need 以上の Apple シリコンの Mac を用意してください。何も置いていません"
  fi
}

# has_version_flag <引数...>: pochi setup の --version (Go の flag なので -version と =値 の形も) があれば真
has_version_flag() {
  for arg in "$@"; do
    case $arg in
      --version | --version=* | -version | -version=*) return 0 ;;
    esac
  done
  return 1
}

main() {
  case $version in
    '' | *[!0-9.]*) fail "リリースから取った setup.sh で実行してください (これは版の入っていない雛形です)" ;;
  esac
  check_platform

  # テストでだけ取得元を差し替える (file:// など)
  base=${POCHI_SETUP_BASE_URL:-https://github.com/shinyaoguri/pochi/releases/download/v$version}

  work=$(mktemp -d "${TMPDIR:-/tmp}/pochi-setup.XXXXXX")
  trap 'rm -rf "$work"' EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM

  echo "pochi v$version の配布物を取ります ($base)"
  curl -fsSL -o "$work/$archive" "$base/$archive" || fail "$archive を取れませんでした。何も置いていません"
  curl -fsSL -o "$work/$sums" "$base/$sums" || fail "$sums を取れませんでした。何も置いていません"

  want=$(awk -v name="$archive" '$2 == name || $2 == "*" name { print $1 }' "$work/$sums")
  case $want in
    '' | *[!0-9a-f]*) fail "$sums に $archive の SHA-256 がありません。何も置いていません" ;;
  esac
  got=$(shasum -a 256 "$work/$archive" | awk '{ print $1 }')
  if [ "$got" != "$want" ]; then
    fail "$archive の SHA-256 が $got で、$sums の $want と合いません。何も置いていません"
  fi
  echo "チェックサムを確かめました ($archive: OK)"

  mkdir "$work/bin"
  tar -xzf "$work/$archive" -C "$work/bin" pochi || fail "$archive から pochi を取り出せませんでした。何も置いていません"
  pochi="$work/bin/pochi"
  if [ ! -f "$pochi" ] || [ -L "$pochi" ] || [ ! -x "$pochi" ]; then
    fail "$archive の pochi が実行できるファイルではありません。何も置いていません"
  fi

  if ! has_version_flag "$@"; then
    set -- "$@" --version "v$version"
  fi
  echo "sudo で pochi setup $* を行います。"
  echo "聞かれるのは、いまログインしているあなたのアカウントのパスワードです (この Mac で sudo を使えるアカウントが要ります)。"
  echo "sudo を使えないアカウントなら、この Mac の管理者に pochi の導入を依頼してください"
  echo

  # curl | sh では標準入力がスクリプトそのものなので、端末があればそちらをつなぐ。テストでだけ端末を差し替える
  tty=${POCHI_SETUP_TTY:-/dev/tty}
  input=
  no_tty=
  if [ ! -t 0 ]; then
    if (: <"$tty") 2>/dev/null; then
      input=$tty
    else
      no_tty=1
    fi
  fi

  # 認証だけを先に済ませ、sudo の失敗 (権限が無い・パスワードの誤り・端末が無い) と pochi setup の失敗を分ける (#178)。
  # どちらも終了 1 になりうるので、終了コードだけでは見分けられない
  status=0
  as_root -v || status=$?
  if [ "$status" -ne 0 ]; then
    sudo_failed "$status"
  fi
  as_root "$pochi" setup "$@" || status=$?
  exit "$status"
}

# as_root <コマンド...>: sudo で動かす。標準入力が端末でなければ、見つけた端末をつなぐ
as_root() {
  if [ -n "$input" ]; then
    # shellcheck disable=SC2024 # 端末を読むのは利用者の権限でよい (root で開く必要は無い)
    sudo "$@" <"$input"
  else
    sudo "$@"
  fi
}

# sudo_failed <sudo の終了コード>: sudo 自身のエラーはそのまま見せたうえで、次にすることを足し、sudo の終了コードで終わる
sudo_failed() {
  echo "setup.sh: sudo で管理者権限を得られなかったので、pochi setup を行っていません。何も置いていません (sudo の終了コード $1)" >&2
  if [ -n "$no_tty" ]; then
    echo "setup.sh: sudo がパスワードを聞く端末がありません。ターミナルのアプリを開き、そこで同じ 1 行を実行し直してください" >&2
  elif ! in_admin_group; then
    account=$(id -un 2>/dev/null || true)
    echo "setup.sh: このアカウント${account:+ ($account)} は、この Mac の管理者グループ (admin) に入っていません。sudo を使えないアカウントなので、この Mac の管理者に pochi の導入を依頼してください" >&2
  else
    echo "setup.sh: パスワードを打ち間違えたときは、同じ 1 行を実行し直してください。sudo を許されていないアカウントなら、この Mac の管理者に pochi の導入を依頼してください" >&2
  fi
  exit "$1"
}

# in_admin_group: いまのアカウントが admin グループに入っていれば真。分からなければ真 (入っていないと決めつけない)
in_admin_group() {
  groups=$(id -Gn 2>/dev/null) || return 0
  case " $groups " in
    *" admin "*) return 0 ;;
  esac
  return 1
}

main "$@"
}
