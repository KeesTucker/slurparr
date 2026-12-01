FROM golang:1.27.4-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /slurparr .
# Empty, so a fresh named volume on /data starts out owned by nonroot.
RUN mkdir /data
# fpcalc fingerprints downloads for AcoustID. Chromaprint's own build is static, so it runs on distroless.
ARG FPCALC_VERSION=1.6.2
ARG FPCALC_SHA256=c968ad4a0821592a79b158fb2e1f46cbe0a22a0a1dbc0743c67d68e75d15d2bb
RUN wget -qO /tmp/fpcalc.tgz https://github.com/acoustid/chromaprint/releases/download/v${FPCALC_VERSION}/chromaprint-fpcalc-${FPCALC_VERSION}-linux-x86_64.tar.gz \
	&& echo "${FPCALC_SHA256}  /tmp/fpcalc.tgz" | sha256sum -c - \
	&& tar -xzf /tmp/fpcalc.tgz -C /tmp \
	&& mv /tmp/chromaprint-fpcalc-${FPCALC_VERSION}-linux-x86_64/fpcalc /fpcalc

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /slurparr /slurparr
COPY --from=build /fpcalc /usr/local/bin/fpcalc
COPY --from=build --chown=nonroot:nonroot /data /data
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s CMD ["/slurparr", "healthcheck"]
ENTRYPOINT ["/slurparr"]
