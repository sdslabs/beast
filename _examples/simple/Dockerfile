FROM ubuntu:24.04

RUN groupadd -g 1337 beast-grp \
    && useradd -u 1337 -g 1337 -ms /bin/bash beast

RUN apt-get update && apt-get install -y --no-install-recommends gcc socat \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /challenge
COPY . /challenge

RUN chmod u+x /challenge/setup.sh && /challenge/setup.sh \
    && chmod 600 /challenge/beast.toml

EXPOSE 10005

USER beast
CMD ["socat", "tcp-l:10005,fork,reuseaddr", "exec:./pwn"]
