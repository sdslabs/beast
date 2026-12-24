FROM ubuntu:24.04

RUN apt-get update && apt-get install -y --no-install-recommends openssh-server sudo  \
    && rm -rf /var/lib/apt/lists/*

# The player logs in as beast and gets passwordless sudo.
RUN groupadd -g 1337 beast-grp \
    && useradd -u 1337 -g 1337 -ms /bin/bash beast \
    && echo 'beast ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/beast \
    && chmod 440 /etc/sudoers.d/beast

# The settings file is a broken symlink; the real one is in the backup folder.
RUN mkdir -p /etc/app /var/backups/app \
    && printf 'mode=production\nworkers=4\nlog_level=warn\n' > /var/backups/app/settings.conf \
    && ln -s /tmp/settings.conf.new /etc/app/settings.conf

EXPOSE 22
CMD ["sleep", "infinity"]
