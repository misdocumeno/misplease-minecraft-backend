FROM golang:1.24-alpine AS build
WORKDIR /src
COPY services/gate/go.mod ./
COPY services/gate/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/gate .

FROM scratch
LABEL org.opencontainers.image.title="misplease-gate"
COPY --from=build /out/gate /gate
USER 65534:65534
EXPOSE 25565 19132/udp 9101
ENTRYPOINT ["/gate"]
