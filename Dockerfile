FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /copyroom ./cmd/copyroom

FROM alpine:3.22
RUN adduser -D -u 10001 copyroom && mkdir /data && chown copyroom /data
COPY --from=build /copyroom /usr/local/bin/copyroom
USER copyroom
ENV COPYROOM_DATA_DIR=/data
VOLUME /data
EXPOSE 8080 2525
HEALTHCHECK --interval=10s --timeout=5s --start-period=10s CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["copyroom"]
CMD ["serve"]
