FROM ubuntu:24.04

RUN apt-get update && apt-get install -y --no-install-recommends curl \
    && rm -rf /var/lib/apt/lists/*

COPY . /check
RUN chmod +x /check/check.sh
