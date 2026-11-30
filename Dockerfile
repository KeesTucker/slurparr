FROM golang:1.27.3-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /slurparr .
# Empty, so a fresh named volume on /data starts out owned by nonroot.
RUN mkdir /data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /slurparr /slurparr
COPY --from=build --chown=nonroot:nonroot /data /data
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s CMD ["/slurparr", "healthcheck"]
ENTRYPOINT ["/slurparr"]
