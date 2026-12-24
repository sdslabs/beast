FROM ubuntu:24.04

RUN apt-get update && apt-get install -y --no-install-recommends openssh-server sudo nginx \
    && rm -rf /var/lib/apt/lists/*

# The player logs in as beast and gets passwordless sudo.
RUN groupadd -g 1337 beast-grp \
    && useradd -u 1337 -g 1337 -ms /bin/bash beast \
    && echo 'beast ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/beast \
    && chmod 440 /etc/sudoers.d/beast

COPY www/ /var/www/site/
COPY site.conf /etc/nginx/sites-available/default
COPY start.sh /usr/local/bin/start-services
RUN chmod +x /usr/local/bin/start-services

EXPOSE 22
CMD ["/usr/local/bin/start-services"]
