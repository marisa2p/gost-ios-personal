GO ?= go
GOTOOLCHAIN ?= go1.20.14
XCFRAMEWORK ?= ../ios/Frameworks/Gostcore.xcframework

.PHONY: test vet build-check xcframework

test:
	GOTOOLCHAIN=$(GOTOOLCHAIN) $(GO) test -v -race ./...

vet:
	GOTOOLCHAIN=$(GOTOOLCHAIN) $(GO) vet ./...

build-check:
	GOTOOLCHAIN=$(GOTOOLCHAIN) $(GO) build ./...

xcframework:
	chmod +x ./build_xcframework.sh
	GOTOOLCHAIN=$(GOTOOLCHAIN) ./build_xcframework.sh $(XCFRAMEWORK)
