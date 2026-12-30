FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod main.go windows.go lifecycle.go ./
COPY web ./web
RUN CGO_ENABLED=0 go build -trimpath -o /budgetscope .
FROM alpine:3.22
RUN addgroup -S app && adduser -S -G app app
COPY --from=build /budgetscope /usr/local/bin/budgetscope
USER app
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/budgetscope"]
