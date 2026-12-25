# Becomes "$@", which is systemd-run, once an administrator has given the password (sidecar_linux_service_install.go).
# systemd waits 25 seconds for a password, and polkit as long as the person takes. In a desktop's own session polkit
# keeps the answer for this one process, so it is asked first and systemd doesn't ask again. In another session it keeps
# none, and systemd asks alone: there is never a second window.
action=org.freedesktop.systemd1.manage-units
case $(pkcheck --action-id "$action" --process $$ 2> /dev/null) in
*retains_authorization_after_challenge*)
	pkcheck --action-id "$action" --process $$ --allow-user-interaction > /dev/null 2>&1
	case $? in
	1 | 3) exit 91 ;;
	2) exit 92 ;;
	esac
	;;
esac
exec "$@"
