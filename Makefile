FG_BOLD := \033[1m
FG_BLACK := \033[30m
FG_WHITE := \033[97m
BG_GREEN := \033[42m
BG_YELLOW := \033[43m
BG_BLUE := \033[44m
BG_PINK := \033[45m
RESET := \033[0m

.PHONY: format test install

# Go 소스와 Markdown·JSON·YAML 파일을 포매팅하고 한국어 문체를 검사한다.
format:
	@echo -e "\n$(BG_GREEN)$(FG_WHITE)$(FG_BOLD) gofmt -w $(RESET)\n"
	@gofmt -w .
	@echo -e "\n$(BG_BLUE)$(FG_WHITE)$(FG_BOLD) prettier $(RESET)\n"
	@npx --yes prettier --write --no-error-on-unmatched-pattern "**/*.md" "**/*.json" "**/*.yml" "**/*.yaml"
	@echo -e "\n$(BG_YELLOW)$(FG_BLACK)$(FG_BOLD) anti-claudeism $(RESET)\n"
	@uv run --no-project python scripts/anti-claudeism/anti_claudeism.py -r . \
		--project-dict scripts/anti-claudeism/project-dictionary.json --check-unused-quotes

# 포매팅, 정적 검사, 테스트를 실행한다.
test:
	@echo -e "\n$(BG_GREEN)$(FG_WHITE)$(FG_BOLD) gofmt -l $(RESET)\n"
	@unformatted="$$(gofmt -l .)"; if [ -n "$$unformatted" ]; then echo "$$unformatted"; exit 1; fi
	@echo -e "\n$(BG_YELLOW)$(FG_BLACK)$(FG_BOLD) go vet $(RESET)\n"
	@go vet ./...
	@echo -e "\n$(BG_PINK)$(FG_WHITE)$(FG_BOLD) go test $(RESET)\n"
	@go test ./...

# mem4j를 ~/.local/bin에 설치한다.
install:
	@go build -o "$(HOME)/.local/bin/mem4j$$(go env GOEXE)" ./cmd/mem4j
