#!/usr/bin/env bash
# Gera pacotes distribuiveis para Linux: .deb e .AppImage
set -euo pipefail

APP_NAME="go-music-player"
BIN_NAME="go-music-player"
APP_ID="br.com.go-music-player"
VERSION="${VERSION:-0.1.0}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DIST="$ROOT/dist"

ARCH_GO="$(go env GOARCH)"
ARCH_DEB="$(dpkg --print-architecture)"
case "$ARCH_GO" in
	amd64) APPIMAGE_ARCH="x86_64" ;;
	arm64) APPIMAGE_ARCH="aarch64" ;;
	*) APPIMAGE_ARCH="$ARCH_GO" ;;
esac

cd "$ROOT"
mkdir -p "$DIST"

echo "Compilando $APP_NAME $VERSION ($ARCH_GO)..."
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$DIST/$BIN_NAME" ./cmd/go-music-player

# Launcher usado tanto pelo .deb (em /usr/bin) quanto pelo AppImage (em usr/bin).
write_launcher() {
	local dest="$1"
	cat > "$dest" <<'EOF'
#!/bin/sh
set -e
# Definida pelo .desktop de autostart. No login nao abrimos a aba do navegador:
# com varios apps em autostart, cada um abrindo a sua aba, o login termina com
# varias abas abertas de uma vez. A interface continua acessivel pela bandeja.
AUTOSTART="${GO_MUSIC_PLAYER_AUTOSTART:-}"
HERE="$(dirname "$(readlink -f "$0")")"

if [ -x "$HERE/go-music-player" ]; then
	BIN="$HERE/go-music-player"
elif [ -x "$HERE/usr/bin/go-music-player" ]; then
	BIN="$HERE/usr/bin/go-music-player"
else
	BIN="/usr/bin/go-music-player"
fi

CONFIG_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/go-music-player"
DATA_DIR="${XDG_DATA_HOME:-$HOME/.local/share}/go-music-player"
mkdir -p "$CONFIG_DIR" "$DATA_DIR"
CONFIG="$CONFIG_DIR/config.json"

WINDOW_TITLE="go-music-player"
OPEN_URL="http://127.0.0.1:7080"
if [ -f "$CONFIG" ]; then
	addr="$(sed -n 's/.*"addr"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$CONFIG" | head -n1)"
	[ -n "$addr" ] && OPEN_URL="http://$addr"
fi

focus_window() {
	[ -n "${DISPLAY:-}" ] || return 1
	if command -v xdotool >/dev/null 2>&1; then
		for id in $(xdotool search --onlyvisible --name "$WINDOW_TITLE" 2>/dev/null || true); do
			xdotool windowactivate --sync "$id" >/dev/null 2>&1 && return 0
		done
	fi
	if command -v wmctrl >/dev/null 2>&1; then
		wmctrl -a "$WINDOW_TITLE" >/dev/null 2>&1 && return 0
	fi
	return 1
}

open_tab() {
	# No login (autostart) nao abre aba; a UI fica disponivel pela bandeja.
	[ -z "$AUTOSTART" ] || return 0
	if command -v xdg-open >/dev/null 2>&1; then
		xdg-open "$OPEN_URL" >/dev/null 2>&1 || true
	elif command -v gio >/dev/null 2>&1; then
		gio open "$OPEN_URL" >/dev/null 2>&1 || true
	fi
}

if command -v curl >/dev/null 2>&1; then
	# Ja existe um go-music-player rodando? Entao nao inicia outro processo.
	INTENT="$(curl -sf --max-time 2 "$OPEN_URL/api/ui/open-intent" 2>/dev/null || true)"
	case "$INTENT" in
	skip)
		# No login nao rouba foco nem notifica: a bandeja ja da acesso a UI.
		if [ -n "$AUTOSTART" ]; then
			exit 0
		fi
		# A interface ja esta aberta numa aba: foca a janela em vez de duplicar.
		if ! focus_window && command -v notify-send >/dev/null 2>&1; then
			notify-send -a go-music-player "go-music-player" "Já está aberto na aba do navegador." >/dev/null 2>&1 || true
		fi
		exit 0
		;;
	open)
		open_tab
		exit 0
		;;
	esac

	# Servidor ainda nao responde: sobe e abre a aba quando ele estiver pronto.
	(
		i=0
		while [ "$i" -lt 80 ]; do
			if curl -sf --max-time 2 "$OPEN_URL/api/ui/state" >/dev/null 2>&1; then
				open_tab
				break
			fi
			i=$((i + 1))
			sleep 0.25
		done
	) &
fi

exec "$BIN" serve -config "$CONFIG" -db "$DATA_DIR/library.db" "$@"
EOF
	chmod 755 "$dest"
}

compute_deps() {
	local pkgs
	pkgs="$(ldd "$DIST/$BIN_NAME" 2>/dev/null \
		| awk '{for(i=1;i<=NF;i++) if($i ~ /^\//) print $i}' \
		| while IFS= read -r lib; do
			real="$(readlink -f "$lib" 2>/dev/null || echo "$lib")"
			dpkg -S "$real" 2>/dev/null | head -1 | cut -d: -f1
		done | sort -u | paste -sd, -)"
	[ -n "$pkgs" ] || pkgs="libc6"
	echo "$pkgs"
}

build_deb() {
	local root="$DIST/.deb-root"
	rm -rf "$root"
	install -d -m 755 "$root/DEBIAN" \
		"$root/usr" \
		"$root/usr/bin" \
		"$root/usr/share" \
		"$root/usr/share/applications" \
		"$root/usr/share/icons" \
		"$root/usr/share/icons/hicolor" \
		"$root/usr/share/icons/hicolor/512x512" \
		"$root/usr/share/icons/hicolor/512x512/apps"

	install -m 755 "$DIST/$BIN_NAME" "$root/usr/bin/$BIN_NAME"
	write_launcher "$root/usr/bin/${BIN_NAME}-app"
	install -m 644 "$ROOT/assets/icon.png" "$root/usr/share/icons/hicolor/512x512/apps/$APP_ID.png"

	cat > "$root/usr/share/applications/$APP_ID.desktop" <<EOF
[Desktop Entry]
Type=Application
Name=$APP_NAME
Comment=Music player server with a web UI
Comment[pt_BR]=Player de musica com servidor e interface web
Exec=/usr/bin/${BIN_NAME}-app
Icon=$APP_ID
Terminal=false
Categories=AudioVideo;Audio;Player;
Keywords=music;player;audio;server;
StartupWMClass=$BIN_NAME
EOF

	local size
	size="$(du -sk "$root/usr" | cut -f1)"
	local deps
	deps="$(compute_deps)"

	cat > "$root/DEBIAN/control" <<EOF
Package: $BIN_NAME
Version: $VERSION
Section: sound
Priority: optional
Architecture: $ARCH_DEB
Installed-Size: $size
Maintainer: go-music-player <noreply@localhost>
Depends: $deps
Recommends: ffmpeg
Description: Player de musica em Go com interface web
 Servidor HTTP em um unico binario, biblioteca em SQLite e streaming
 de audio com suporte a Range. A UI e aberta no navegador.
EOF

	cat > "$root/DEBIAN/postinst" <<'EOF'
#!/bin/sh
set -e
if command -v update-desktop-database >/dev/null 2>&1; then
	update-desktop-database -q /usr/share/applications || true
fi
if command -v gtk-update-icon-cache >/dev/null 2>&1; then
	gtk-update-icon-cache -q -t -f /usr/share/icons/hicolor || true
fi
exit 0
EOF

	cat > "$root/DEBIAN/postrm" <<'EOF'
#!/bin/sh
set -e
if command -v update-desktop-database >/dev/null 2>&1; then
	update-desktop-database -q /usr/share/applications || true
fi
if command -v gtk-update-icon-cache >/dev/null 2>&1; then
	gtk-update-icon-cache -q -t -f /usr/share/icons/hicolor || true
fi
exit 0
EOF

	chmod 644 "$root/usr/share/applications/$APP_ID.desktop" "$root/DEBIAN/control"
	chmod 755 "$root/DEBIAN/postinst" "$root/DEBIAN/postrm"
	(cd "$root" && find usr -type f -print0 | sort -z | xargs -0 md5sum > DEBIAN/md5sums)
	chmod 644 "$root/DEBIAN/md5sums"

	dpkg-deb --root-owner-group --build "$root" "$DIST/${BIN_NAME}_${VERSION}_${ARCH_DEB}.deb" >/dev/null
	echo "DEB:     $DIST/${BIN_NAME}_${VERSION}_${ARCH_DEB}.deb"
}

build_appimage() {
	local appdir="$DIST/$APP_NAME.AppDir"
	rm -rf "$appdir"
	mkdir -p "$appdir/usr/bin" \
		"$appdir/usr/share/applications" \
		"$appdir/usr/share/icons/hicolor/512x512/apps"

	install -m 755 "$DIST/$BIN_NAME" "$appdir/usr/bin/$BIN_NAME"
	write_launcher "$appdir/usr/bin/${BIN_NAME}-app"
	install -m 644 "$ROOT/assets/icon.png" "$appdir/usr/share/icons/hicolor/512x512/apps/$BIN_NAME.png"
	install -m 644 "$ROOT/assets/icon.png" "$appdir/$BIN_NAME.png"
	ln -sf "$BIN_NAME.png" "$appdir/.DirIcon"

	cat > "$appdir/$BIN_NAME.desktop" <<EOF
[Desktop Entry]
Type=Application
Name=$APP_NAME
Comment=Music player server with a web UI
Comment[pt_BR]=Player de musica com servidor e interface web
Exec=${BIN_NAME}-app
Icon=$BIN_NAME
Terminal=false
Categories=AudioVideo;Audio;Player;
Keywords=music;player;audio;server;
StartupWMClass=$BIN_NAME
EOF
	cp "$appdir/$BIN_NAME.desktop" "$appdir/usr/share/applications/$APP_ID.desktop"

	cat > "$appdir/AppRun" <<EOF
#!/bin/sh
HERE="\$(dirname "\$(readlink -f "\$0")")"
exec "\$HERE/usr/bin/${BIN_NAME}-app" "\$@"
EOF
	chmod +x "$appdir/AppRun"

	local tool="$HOME/.cache/appimagetool/appimagetool-${APPIMAGE_ARCH}.AppImage"
	if [ ! -x "$tool" ]; then
		mkdir -p "$(dirname "$tool")"
		echo "Baixando appimagetool..."
		curl -fL -o "$tool" \
			"https://github.com/AppImage/AppImageKit/releases/download/continuous/appimagetool-${APPIMAGE_ARCH}.AppImage"
		chmod +x "$tool"
	fi

	APPIMAGE_EXTRACT_AND_RUN=1 ARCH="$APPIMAGE_ARCH" "$tool" "$appdir" \
		"$DIST/${BIN_NAME}-${VERSION}-${ARCH_GO}.AppImage" >/dev/null
	echo "AppImage: $DIST/${BIN_NAME}-${VERSION}-${ARCH_GO}.AppImage"
}

case "${1:-all}" in
	deb)
		build_deb
		;;
	appimage)
		build_appimage
		;;
	all | "")
		build_deb
		build_appimage
		;;
	*)
		echo "uso: $0 [deb|appimage|all]" >&2
		exit 2
		;;
esac

rm -rf "$DIST/.deb-root" "$DIST/$APP_NAME.AppDir" "$DIST/$BIN_NAME"

echo "Concluido. Pacotes em: $DIST"
