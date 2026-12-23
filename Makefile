.PHONY: build web billing test
build: web billing
	CGO_ENABLED=$(if $(filter Darwin,$(shell uname -s)),1,0) go build -trimpath -ldflags="-s -w" -o bin/leftcue ./cmd/leftcue

billing:
	./native/build.sh

web:
	cd web && npm ci --ignore-scripts --no-fund --no-audit && npm run build

test:
	go test ./...
	go vet ./...
	./native/build.sh test
	cd web && npm test
