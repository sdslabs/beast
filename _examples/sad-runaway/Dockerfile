FROM ubuntu:24.04

RUN apt-get update && apt-get install -y --no-install-recommends openssh-server sudo procps \
    && rm -rf /var/lib/apt/lists/*

# The player logs in as beast and gets passwordless sudo.
RUN groupadd -g 1337 beast-grp \
    && useradd -u 1337 -g 1337 -ms /bin/bash beast \
    && echo 'beast ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/beast \
    && chmod 440 /etc/sudoers.d/beast

COPY worker.sh /usr/local/bin/worker
COPY miner.sh /opt/.cache/kworkerd
COPY update-agent.sh /usr/local/bin/update-agent
COPY start.sh /usr/local/bin/start-services
RUN mkdir -p /var/lib/worker \
    && chmod +x /usr/local/bin/worker /opt/.cache/kworkerd /usr/local/bin/update-agent /usr/local/bin/start-services

EXPOSE 22
CMD ["/usr/local/bin/start-services"]
