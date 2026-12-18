FROM ubuntu:24.04

RUN apt-get update && apt-get install -y --no-install-recommends openssh-server sudo python3 \
    && rm -rf /var/lib/apt/lists/*

# The player logs in as beast and gets passwordless sudo.
RUN groupadd -g 1337 beast-grp \
    && useradd -u 1337 -g 1337 -ms /bin/bash beast \
    && echo 'beast ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/beast \
    && chmod 440 /etc/sudoers.d/beast

COPY app/server.py /opt/app/server.py
COPY app/app.conf /etc/app/app.conf
COPY app/handover.txt /home/beast/handover.txt
COPY start.sh /usr/local/bin/start-services
RUN chmod +x /usr/local/bin/start-services && chown beast:beast-grp /home/beast/handover.txt

EXPOSE 22 8080
CMD ["/usr/local/bin/start-services"]
