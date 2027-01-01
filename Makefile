.PHONY: build install fmt vet test-commit-messages

build:
	go build -o gh-fleet .

install:
	go install .

fmt:
	gofmt -w main.go

vet:
	go vet ./...

test-commit-messages:
	python3 -m unittest discover -s tests -p 'test_commit_message_policy.py' -v
	python3 -m unittest discover -s tests -p 'test_pr_gate.py' -v
