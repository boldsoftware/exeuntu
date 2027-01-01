
# Print exe.dev message (only in interactive shells)
if [[ $- == *i* ]]; then
    _exe_fqdn=$(hostname -f 2>/dev/null || printf '%s' "${HOSTNAME:-localhost}")
    echo ""
    echo "You are on ${_exe_fqdn}. The disk is persistent. You have 'sudo'."
    echo ""
    echo 'For support and documentation, "ssh exe.dev" or visit https://exe.dev/'
    echo ""

    # Build shelley/xterm URLs based on cached hostname
    _exe_url() {
        if [[ "$_exe_fqdn" == *.* ]]; then
            printf 'https://%s.%s.%s/' "${_exe_fqdn%%.*}" "$1" "${_exe_fqdn#*.}"
        else
            printf 'https://%s.%s.exe.xyz/' "$_exe_fqdn" "$1"
        fi
    }

    case $((RANDOM % 6)) in
        0) printf '%s\n' 'Read exe.dev docs at https://exe.dev/docs' ;;
        1) printf 'Shelley, our coding agent, is running at %s\n' "$(_exe_url shelley)" ;;
        2) printf '%s\n' 'Docker is installed and works; try "docker run --rm alpine:latest echo hello world"' ;;
        3) printf 'If you run an http webserver on port 4444, you can access it securely at https://%s:4444\nTry it with "python3 -m http.server 4444"\n' "$_exe_fqdn" ;;
        4) printf '%s\n' 'ssh into exe.dev to manage the HTTP proxy and sharing for this VM' ;;
        5) printf 'There is a web-based terminal at %s\n' "$(_exe_url xterm)" ;;
    esac
    unset -f _exe_url
    unset _exe_fqdn

    echo ""
fi
