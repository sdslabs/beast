FROM ubuntu:24.04
RUN apt-get update && apt-get install -y --no-install-recommends gcc libc6-dev socat && rm -rf /var/lib/apt/lists/*
WORKDIR /challenge
COPY pwn_me.c setup.sh ./
RUN bash setup.sh
USER 1337:1337
CMD ["socat", "TCP-LISTEN:9999,reuseaddr,fork", "EXEC:./pwn"]
