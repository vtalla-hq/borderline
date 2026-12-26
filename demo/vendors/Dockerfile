FROM golang:1.27.5-alpine3.25 AS build
WORKDIR /src
COPY go.mod main.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/vendors .

FROM scratch
COPY --from=build /out/vendors /vendors
USER 65532:65532
ENTRYPOINT ["/vendors"]
