#!/bin/sh
# Снимает экраны mockups.html в PNG (2x). Нужен Google Chrome.
set -eu
cd "$(dirname "$0")"
CHROME="${CHROME:-/Applications/Google Chrome.app/Contents/MacOS/Google Chrome}"
shot() { # имя ширина высота
  "$CHROME" --headless=new --disable-gpu --hide-scrollbars --force-device-scale-factor=2 \
    --window-size="$2,$3" --screenshot="$PWD/$1.png" "file://$PWD/mockups.html#$1" >/dev/null 2>&1
}
shot window 1440 900
shot panel-views 1592 880
shot panel-states 1504 758
shot dialog-overview 800 680
shot dialog-automations 800 680
shot dialog-memory 800 680
shot dialog-channels 1560 472
shot new-bot 1560 720
shot first-run 1440 760
