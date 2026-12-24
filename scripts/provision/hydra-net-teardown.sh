#!/usr/bin/env bash
set -euo pipefail

HYDRA_NET_NAME="${HYDRA_NET_NAME:-hydra-net}"
HYDRA_BRIDGE_NAME="${HYDRA_BRIDGE_NAME:-hydra0}"
HYDRA_CHAIN="BEAST-${HYDRA_BRIDGE_NAME}"
IPTABLES_COMMENT_PREFIX="beast:${HYDRA_NET_NAME}"
REMOVE_NETWORK=false

for arg in "$@"; do
    case "$arg" in
        --remove-network)
            REMOVE_NETWORK=true
            ;;
        *)
            echo "unknown argument: $arg" >&2
            exit 1
            ;;
    esac
done

if [ "$(id -u)" -eq 0 ]; then
    SUDO=()
else
    SUDO=(sudo)
fi

need_cmd() {
    if ! command -v "$1" >/dev/null 2>&1; then
        echo "required command not found: $1" >&2
        exit 1
    fi
}

iptables_cmd() {
    "${SUDO[@]}" iptables -w "$@"
}

hydra_network_exists() {
    local names
    # Unlike "network inspect", this fails if Docker cannot be reached.
    names="$(docker network ls --format '{{.Name}}')" || exit 1
    grep -Fxq -- "$HYDRA_NET_NAME" <<<"$names"
}

remove_network() {
    if ! hydra_network_exists; then
        echo "hydra network does not exist: $HYDRA_NET_NAME"
        return
    fi

    if [ "$REMOVE_NETWORK" != true ]; then
        echo "refusing to remove the firewall rules while $HYDRA_NET_NAME exists; use --remove-network to remove both" >&2
        exit 1
    fi

    # Docker itself refuses if a container is attached, even one that has just
    # been started. Then this script stops here and the rules stay in place.
    docker network rm "$HYDRA_NET_NAME" >/dev/null
    echo "removed hydra network: $HYDRA_NET_NAME"
}

remove_iptables_rule() {
    while iptables_cmd -C "$@" >/dev/null 2>&1; do
        iptables_cmd -D "$@"
    done
}

remove_firewall_rules() {
    remove_iptables_rule PREROUTING -t mangle -i "$HYDRA_BRIDGE_NAME" -j "$HYDRA_CHAIN"
    if iptables_cmd -t mangle -S "$HYDRA_CHAIN" >/dev/null 2>&1; then
        iptables_cmd -t mangle -F "$HYDRA_CHAIN"
        iptables_cmd -t mangle -X "$HYDRA_CHAIN"
    fi

    # Earlier versions of hydra-net-setup.sh added these to the filter table.
    local match=(-i "$HYDRA_BRIDGE_NAME" -m conntrack --ctstate)
    remove_iptables_rule DOCKER-USER "${match[@]}" ESTABLISHED,RELATED \
        -m comment --comment "${IPTABLES_COMMENT_PREFIX}:allow-established" -j RETURN
    remove_iptables_rule DOCKER-USER "${match[@]}" NEW \
        -m comment --comment "${IPTABLES_COMMENT_PREFIX}:drop-forward-new" -j DROP
    remove_iptables_rule INPUT "${match[@]}" NEW \
        -m comment --comment "${IPTABLES_COMMENT_PREFIX}:drop-host-new" -j DROP

    echo "hydra firewall rules are removed"
}

need_cmd docker
need_cmd iptables

# Network first: the rules must outlive every container they contain.
remove_network
remove_firewall_rules
