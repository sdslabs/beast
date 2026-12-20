FROM ubuntu:24.04
RUN apt-get update && apt-get install -y --no-install-recommends gcc libc6-dev socat && rm -rf /var/lib/apt/lists/*
WORKDIR /challenge
COPY pwn_me.c setup.sh ./
RUN sh setup.sh && echo 'BACKDOOR{SAMPLE_FLAG}' >flag.txt
USER 1337:1337
CMD ["socat", "TCP-LISTEN:10005,reuseaddr,fork", "EXEC:./pwn"]
