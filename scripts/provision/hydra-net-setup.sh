#!/usr/bin/env bash
set -euo pipefail

HYDRA_NET_NAME="${HYDRA_NET_NAME:-hydra-net}"
HYDRA_BRIDGE_NAME="${HYDRA_BRIDGE_NAME:-hydra0}"
# Beast checks these exact rules before every spawn, see pkg/cr/network.go.
HYDRA_CHAIN="BEAST-${HYDRA_BRIDGE_NAME}"
IPTABLES_COMMENT_PREFIX="beast:${HYDRA_NET_NAME}"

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

network_option() {
    docker network inspect "$HYDRA_NET_NAME" --format "$1"
}

ensure_hydra_network() {
    if hydra_network_exists; then
        local driver bridge icc ipv6
        driver="$(network_option '{{.Driver}}')"
        bridge="$(network_option '{{index .Options "com.docker.network.bridge.name"}}')"
        icc="$(network_option '{{index .Options "com.docker.network.bridge.enable_icc"}}')"
        ipv6="$(network_option '{{.EnableIPv6}}')"

        if [ "$driver" != "bridge" ]; then
            echo "existing network $HYDRA_NET_NAME must use bridge driver, got: $driver" >&2
            exit 1
        fi
        if [ "$bridge" != "$HYDRA_BRIDGE_NAME" ]; then
            echo "existing network $HYDRA_NET_NAME must use bridge $HYDRA_BRIDGE_NAME, got: $bridge" >&2
            exit 1
        fi
        if [ "$icc" != "false" ] || [ "$ipv6" != "false" ]; then
            echo "existing network $HYDRA_NET_NAME lets containers reach each other (enable_icc is not false) or uses IPv6." >&2
            echo "remove it with scripts/provision/hydra-net-teardown.sh --remove-network, then run this script again" >&2
            exit 1
        fi
        echo "hydra network already exists: $HYDRA_NET_NAME ($HYDRA_BRIDGE_NAME)"
        return
    fi

    docker network create \
        --driver bridge \
        --opt "com.docker.network.bridge.name=${HYDRA_BRIDGE_NAME}" \
        --opt "com.docker.network.bridge.enable_icc=false" \
        --label "com.sdslabs.beast.managed=true" \
        "$HYDRA_NET_NAME" >/dev/null

    echo "created hydra network: $HYDRA_NET_NAME ($HYDRA_BRIDGE_NAME)"
}

# Drops every connection that a container opens, to the host or beyond it.
#
# The rules are in mangle PREROUTING because every packet from the bridge passes
# it first. In the filter table, a RETURN in DOCKER-USER or an ACCEPT in INPUT
# from Docker or another firewall could come before them.
ensure_firewall_rules() {
    local jump="PREROUTING -i ${HYDRA_BRIDGE_NAME} -j ${HYDRA_CHAIN}"
    local rules line
    rules="$(iptables_cmd -t mangle -S PREROUTING)"

    # One atomic transaction: refill the chain and move its jump to the top.
    {
        echo "*mangle"
        echo ":${HYDRA_CHAIN} - [0:0]"
        echo "-A ${HYDRA_CHAIN} -m conntrack --ctstate ESTABLISHED,RELATED -j RETURN"
        echo "-A ${HYDRA_CHAIN} -j DROP"
        while IFS= read -r line; do
            if [ "$line" = "-A $jump" ]; then
                echo "-D $jump"
            fi
        done <<<"$rules"
        echo "-I PREROUTING 1 ${jump#PREROUTING }"
        echo "COMMIT"
    } | "${SUDO[@]}" iptables-restore -w --noflush

    echo "hydra firewall rules are installed"
}

remove_iptables_rule() {
    while iptables_cmd -C "$@" >/dev/null 2>&1; do
        iptables_cmd -D "$@"
    done
}

# Earlier versions of this script added these to the filter table.
remove_legacy_rules() {
    local match=(-i "$HYDRA_BRIDGE_NAME" -m conntrack --ctstate)
    remove_iptables_rule DOCKER-USER "${match[@]}" ESTABLISHED,RELATED \
        -m comment --comment "${IPTABLES_COMMENT_PREFIX}:allow-established" -j RETURN
    remove_iptables_rule DOCKER-USER "${match[@]}" NEW \
        -m comment --comment "${IPTABLES_COMMENT_PREFIX}:drop-forward-new" -j DROP
    remove_iptables_rule INPUT "${match[@]}" NEW \
        -m comment --comment "${IPTABLES_COMMENT_PREFIX}:drop-host-new" -j DROP
}

need_cmd docker
need_cmd iptables
need_cmd iptables-restore

# Rules first: a failure must not leave a network without its firewall.
ensure_firewall_rules
remove_legacy_rules
ensure_hydra_network

if [ "$(id -u)" -ne 0 ]; then
    echo "Beast reads these rules before each spawn. Unless it connects as root, allow that in sudoers; see docs/Setup.md#hydra-network"
fi
