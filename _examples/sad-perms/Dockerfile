FROM ubuntu:24.04

RUN apt-get update && apt-get install -y --no-install-recommends openssh-server sudo  \
    && rm -rf /var/lib/apt/lists/*

# The player logs in as beast and gets passwordless sudo.
RUN groupadd -g 1337 beast-grp \
    && useradd -u 1337 -g 1337 -ms /bin/bash beast \
    && echo 'beast ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/beast \
    && chmod 440 /etc/sudoers.d/beast

# The service runs as "app" but cannot write to its data folder.
RUN useradd -r -u 2001 -s /usr/sbin/nologin app \
    && mkdir -p /var/lib/app \
    && chmod 755 /var/lib/app

COPY heartbeat.sh /usr/local/bin/heartbeat
COPY start.sh /usr/local/bin/start-services
RUN chmod +x /usr/local/bin/heartbeat /usr/local/bin/start-services

EXPOSE 22
CMD ["/usr/local/bin/start-services"]
