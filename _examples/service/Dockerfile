FROM ubuntu:24.04

RUN groupadd -g 1337 beast-grp \
    && useradd -u 1337 -g 1337 -ms /bin/bash beast

RUN apt-get update && apt-get install -y --no-install-recommends gcc xinetd \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /challenge
COPY . /challenge

RUN chmod u+x /challenge/setup.sh && /challenge/setup.sh \
    && chmod +x /challenge/pwn \
    && echo "CTF{sample_flag}" > /challenge/flag.txt \
    && chmod 444 /challenge/flag.txt \
    && chmod 600 /challenge/beast.toml

RUN printf '%s\n' \
    'service service' \
    '{' \
    '    disable     = no' \
    '    type        = UNLISTED' \
    '    wait        = no' \
    '    server      = /bin/sh' \
    '    server_args = -c cd${IFS}/challenge;exec${IFS}/challenge/pwn' \
    '    socket_type = stream' \
    '    protocol    = tcp' \
    '    user        = beast' \
    '    port        = 10004' \
    '    bind        = 0.0.0.0' \
    '    instances   = UNLIMITED' \
    '    flags       = REUSE' \
    '    per_source  = 5' \
    '    rlimit_cpu  = 20' \
    '    rlimit_as   = 512M' \
    '}' > /etc/xinetd.d/pwn_service

EXPOSE 10004

CMD ["xinetd", "-dontfork"]
