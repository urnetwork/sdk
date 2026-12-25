# The one step of an install that runs as root (sidecar_linux_service_install.go): <kind> <file> <sha256> <release code> <apt key>.
# Its output goes to the system's journal, as the unit urnetwork-install.
set -eu
kind=$1
unit=urnetworkd.service

if [ "$kind" = start ]; then
	exec systemctl enable --now "$unit"
fi
file=$2 sum=$3 code=$4 key=$5

# another update may have come first, and a service is never replaced by an older one
for program in /usr/lib/urnetwork/urnetworkd /usr/local/lib/urnetwork/urnetworkd; do
	[ -x "$program" ] || continue
	have=$("$program" --version | sed -n 's/^urnetworkd [^ ]*-\([0-9][0-9]*\) .*/\1/p')
	[ "${have:-0}" -le "$code" ] || exit 94
done

# a program of the person's could change the file while it is read: root's own copy is checked, and only that is used
folder=$(mktemp -d /var/tmp/urnetwork-install.XXXXXXXX)
trap 'rm -rf -- "$folder"' EXIT
chmod 755 "$folder"
package=$folder/$(basename -- "$file")
cp -- "$file" "$package"
chmod 644 "$package"
echo "$sum  $package" | sha256sum -c --quiet || exit 93

case $kind in
deb)
	export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1
	apt-get -o DPkg::Lock::Timeout=300 install -y --reinstall "$package"
	# later releases come with the system's own updates. The file is the one that install.sh writes
	sources=/etc/apt/sources.list.d/urnetwork.sources
	if [ ! -e "$sources" ]; then
		mkdir -p /etc/apt/keyrings
		echo "$key" | base64 -d > /etc/apt/keyrings/urnetwork-archive-keyring.gpg
		chmod 644 /etc/apt/keyrings/urnetwork-archive-keyring.gpg
		printf 'Types: deb\nURIs: https://apt.ur.io\nSuites: stable\nComponents: main\nSigned-By: /etc/apt/keyrings/urnetwork-archive-keyring.gpg\n' > "$sources"
		chmod 644 "$sources"
	fi
	;;
dnf)
	if rpm -q "$(rpm -qp --nosignature "$package")" > /dev/null; then
		dnf reinstall -y "$package"
	else
		dnf install -y "$package"
	fi
	;;
zypper)
	zypper --non-interactive install --force --allow-unsigned-rpm "$package" || said=$?
	# these come after an install that went through, 106 where one of the repositories didn't answer
	case ${said:-0} in
	0 | 102 | 103 | 106 | 107) ;;
	*) exit 1 ;;
	esac
	;;
pacman) pacman -U --noconfirm "$package" ;;
archive)
	tar -xzf "$package" -C "$folder"
	bash "$folder/urnetwork-daemon/install.sh" --no-apt --yes
	;;
*) exit 2 ;;
esac
# the helper of before stays for 20 seconds after it was last wanted, and may not know the act that is pressed next
systemctl stop ur-unlock.service || :
systemctl daemon-reload
# a service that ran through an update may still be the old one
systemctl enable "$unit"
systemctl restart "$unit"
