FROM golang:1.27.5-alpine3.25 AS build
WORKDIR /src
COPY go.mod main.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/accounts .

FROM scratch
COPY --from=build /out/accounts /accounts
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/accounts"]
