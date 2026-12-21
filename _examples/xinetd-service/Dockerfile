FROM ubuntu:24.04
RUN apt-get update && apt-get install -y --no-install-recommends gcc libc6-dev xinetd && rm -rf /var/lib/apt/lists/* && useradd -u 1337 beast
WORKDIR /challenge
COPY pwn_me.c setup.sh flag.txt ./
COPY ctf.xinetd /etc/xinetd.d/pwn_service
RUN sh setup.sh
USER beast
CMD ["xinetd", "-dontfork", "-filelog", "/dev/stderr"]
