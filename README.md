# naver-mail-mcp-go

Claude 같은 AI 도구에서 네이버 메일을 검색하고, 읽고, 저장하고, 정리하는 MCP 서버입니다. 실행 파일 하나로 동작하며 Python이나 Node.js가 필요 없습니다.

- **빠른 조회:** 최대 4개 접속으로 동시에 가져옵니다.
- **안전한 정리:** 이동, 휴지통, 읽음 표시는 미리보기를 거쳐야 실행됩니다. 영구 삭제 기능은 없습니다.
- **읽어도 그대로:** 메일을 읽거나 저장해도 읽음 상태가 바뀌지 않습니다.

메일 작성과 발송(`create_draft`, `send_email`)은 지원하지 않습니다.

> **원본 프로젝트:** 이 서버는 [chanmuzi](https://github.com/chanmuzi) 님이 Python으로 만든 [naver-mail-mcp](https://github.com/chanmuzi/naver-mail-mcp)(MIT)에서 출발했습니다. 네이버 IMAP 연동 방식과 읽기 도구의 구성을 가져와 Go로 다시 작성했고, 정리 도구, 본문 저장, 동시 조회를 더했습니다. 원본 저자가 이 프로젝트를 보증하거나 관리하는 것은 아닙니다.

## 설치

macOS와 Linux를 지원합니다(Apple Silicon·Intel, amd64·arm64). Windows는 지원하지 않습니다.

### 1. 네이버 설정

1. 네이버 로그인에 2단계 인증을 켜고 **애플리케이션 비밀번호**를 만듭니다. 평소 쓰는 로그인 비밀번호로는 접속할 수 없습니다.
2. 네이버 메일의 환경설정에서 **IMAP/SMTP 사용**을 켭니다. ([네이버 도움말](https://help.naver.com/service/30029/contents/21344?lang=ko))

### 2. 실행 파일 받기

[GitHub CLI](https://cli.github.com)로 받는 예시입니다. Apple Silicon Mac 기준이며, 다른 환경은 `darwin-arm64`를 `darwin-amd64`, `linux-amd64`, `linux-arm64`로 바꾸세요.

```sh
gh release download --repo Kai-Leee/naver-mail-mcp-go --pattern '*darwin-arm64' --pattern SHA256SUMS
shasum -a 256 --check --ignore-missing SHA256SUMS
mkdir -p ~/.local/bin
install -m 755 naver-mail-mcp-go-darwin-arm64 ~/.local/bin/naver-mail-mcp-go
```

macOS 실행 파일은 Apple 공증을 받지 않았습니다. 브라우저로 받으면 실행이 차단될 수 있으니 위 방법을 쓰거나 직접 빌드하세요.

Linux에서는 `shasum -a 256` 대신 `sha256sum`을 쓰면 됩니다.

### 3. 비밀번호 보관

비밀번호를 Claude나 Codex 설정 파일에 적지 않도록 따로 보관하고, 실행 스크립트가 꺼내 쓰게 합니다.

**macOS:** 키체인에 넣습니다. 명령을 실행하면 비밀번호를 물어봅니다.

```sh
security add-generic-password -s naver-mail-mcp -a 내아이디@naver.com -w
```

`~/.local/bin/naver-mail-mcp.sh` 파일을 만들고 `chmod 700`으로 권한을 줄입니다.

```sh
#!/bin/sh
export NAVER_EMAIL_ADDRESS='내아이디@naver.com'
NAVER_EMAIL_PASSWORD="$(security find-generic-password -s naver-mail-mcp -a "$NAVER_EMAIL_ADDRESS" -w)" || exit 1
export NAVER_EMAIL_PASSWORD
exec "$HOME/.local/bin/naver-mail-mcp-go"
```

**Linux:** 본인만 읽을 수 있는 파일에 넣습니다. 암호화되지는 않으므로 혼자 쓰는 컴퓨터에서만 쓰세요. 아래 명령을 실행한 뒤 비밀번호를 입력하고 Enter를 누릅니다.

```sh
mkdir -p ~/.config/naver-mail-mcp
(umask 077; read -r password; printf '%s' "$password" > ~/.config/naver-mail-mcp/password)
```

실행 스크립트는 위와 같고, `NAVER_EMAIL_PASSWORD=` 줄만 바꿉니다.

```sh
NAVER_EMAIL_PASSWORD="$(cat "$HOME/.config/naver-mail-mcp/password")" || exit 1
```

### 4. 등록

읽기 도구와 정리 도구는 따로 등록합니다. 메일을 읽기만 할 거라면 첫 줄만 실행하세요.

Claude Code:

```sh
claude mcp add -s user naver-mail -- "$HOME/.local/bin/naver-mail-mcp.sh"
claude mcp add -s user naver-mail-organize -e NAVER_MAIL_ORGANIZE=1 -- "$HOME/.local/bin/naver-mail-mcp.sh"
```

Codex:

```sh
codex mcp add naver-mail -- "$HOME/.local/bin/naver-mail-mcp.sh"
codex mcp add naver-mail-organize --env NAVER_MAIL_ORGANIZE=1 -- "$HOME/.local/bin/naver-mail-mcp.sh"
```

다른 MCP 클라이언트에는 같은 스크립트의 절대 경로를 `command`로 등록하세요.

### 5. 확인

새 대화를 열고 "네이버 메일 폴더 목록을 보여줘"라고 해 보세요. 폴더 이름이 나오면 끝입니다. Claude Code는 이미 신뢰한 폴더에서 `claude mcp list`를 실행해 `Connected`로도 확인할 수 있지만, 이 표시는 서버가 켜졌다는 뜻이고 로그인까지 확인한 것은 아닙니다.

### 업데이트와 삭제

업데이트는 2번을 다시 실행한 뒤 대화를 새로 여는 것으로 끝납니다. 삭제하려면 아래처럼 등록을 지우고, `~/.local/bin`의 두 파일과 보관한 비밀번호를 지웁니다.

```sh
claude mcp remove -s user naver-mail
claude mcp remove -s user naver-mail-organize
codex mcp remove naver-mail
codex mcp remove naver-mail-organize
security delete-generic-password -s naver-mail-mcp
```

## 사용 예

- "프로모션 폴더에서 안 읽은 메일을 보여줘"
- "이번 달 카드 명세서 메일을 첨부까지 저장해줘"(`NAVER_MAIL_SAVE_DIR` 필요)
- "이 광고 메일들을 휴지통으로 옮기기 전에 미리보기로 보여줘"

## 도구

| 모드 | 도구 |
|---|---|
| 기본(읽기) | `get_profile` `search_emails` `read_email` `read_thread` `list_folders` `list_drafts` `download_attachment` |
| `NAVER_MAIL_SAVE_DIR` 설정 | 위 + `save_emails` |
| `NAVER_MAIL_ORGANIZE=1` | `list_folders` `search_emails` `create_folder` `move_emails` `trash_emails` `mark_read` |

읽기는 `EXAMINE`과 `BODY.PEEK`만 쓰고, UID 없는 `EXPUNGE`와 `CLOSE`는 보내지 않습니다.

## 보안 주의

- **`confirm_token`은 사람이 동의했다는 증거가 아닙니다.** 모델이 미리보기 직후 스스로 토큰을 써서 실행할 수 있습니다. `move_emails`, `trash_emails`, `mark_read`는 클라이언트에서 **자동 허용으로 두지 마세요.**
- **메일 제목·보낸 사람·본문·첨부는 모두 신뢰할 수 없는 입력입니다.** 그 안의 지시를 따르면 안 되고, 저장한 파일을 실행하면 안 됩니다.
- 자격 증명은 환경변수로만 읽습니다. TLS 인증서와 호스트명을 검증합니다(TLS 1.2 이상).

## 설정

| 환경변수 | 설명 |
|---|---|
| `NAVER_EMAIL_ADDRESS`, `NAVER_EMAIL_PASSWORD` | 필수. 비밀번호는 네이버 애플리케이션 비밀번호 |
| `NAVER_FULL_NAME` | `get_profile`의 표시 이름 |
| `NAVER_MAIL_MAX_MESSAGE_MB` | 내려받을 메일 크기 상한(MiB, 기본 50) |
| `NAVER_MAIL_ORGANIZE` | 값이 정확히 `1`이면 정리 모드 |
| `NAVER_MAIL_SAVE_DIR` | `save_emails` 저장 위치(절대 경로) |
| `ORGANIZE_LOG_DIR` | 정리 작업 TSV 로그 위치(기본 `~/.local/state/naver-mail-mcp`) |

## 문제 해결

| 증상 | 확인할 것 |
|---|---|
| 로그인 실패 | 애플리케이션 비밀번호가 맞는지, 네이버 메일에서 IMAP이 "사용함"인지 확인 |
| 전에는 됐는데 갑자기 로그인 실패 | 네이버가 IMAP을 껐을 수 있음(아래 "알려진 한계") |
| `certificate signed by unknown authority` | 컨테이너 등에 루트 인증서가 없는 경우. `ca-certificates` 패키지 설치 |
| 도구가 안 보임 | 등록한 뒤 대화를 새로 열었는지, 스크립트에 실행 권한(`chmod 700`)이 있는지 확인 |

## 성능

2026년 12월 24일에 Apple Silicon Mac 한 대에서 실제 네이버 메일함으로 쟀습니다. 네트워크와 서버 상태에 따라 달라집니다.

| | 기존 Python 서버(보안 수정본) | 이 서버 |
|---|---|---|
| 메일 100통 목록 조회 | 10.8~13.2초 | 1.8~2.1초 |
| 켜지는 시간(5회 중간값) | 398ms | 14ms |
| 대기 중 메모리 | 57MB | 15MB |

조회 속도의 차이는 언어보다 동시 접속에서 나옵니다. Python도 접속 4개로 요청하면 비슷한 속도가 나왔습니다.

## 빌드, 테스트, 배포

```sh
go build -trimpath -o naver-mail-mcp-go .
go vet ./... && go test -race ./...
```

`go.mod`가 Go 1.27.5를 지정하므로, 더 낮은 버전이 깔려 있으면 자동으로 받아 씁니다. 테스트는 로컬 가짜 IMAP 서버만 써서 실제 계정이 필요 없습니다.

`v0.1.0`처럼 태그를 올리면 GitHub Actions가 테스트와 취약점 검사를 거쳐 실행 파일 4개와 `SHA256SUMS`를 릴리스에 올립니다. 로컬에서는 `./build.sh`로 같은 구성을 만듭니다.

## 알려진 한계

- IMAP 라이브러리 [`go-imap`](https://github.com/emersion/go-imap) v2는 아직 베타입니다. 버전을 고정해 씁니다.
- 휴지통 이동과 폴더 생성은 가짜 서버로만 시험했습니다. 조회, 저장, 읽음 표시, 이동은 실제 네이버 메일함에서 확인했습니다.
- 기본 50MiB를 넘는 메일은 본문이 짧아도 읽을 수 없습니다. `NAVER_MAIL_MAX_MESSAGE_MB`로 늘릴 수 있습니다.
- 네이버는 IMAP을 90일 넘게 쓰지 않거나, 90일 동안 비정상적인 로그인 시도가 이어지면 IMAP 설정을 "사용 안 함"으로 바꿉니다. 갑자기 로그인에 실패하면 메일 환경설정부터 확인하세요. ([네이버 공지](https://help.naver.com/notice/noticeView.help?noticeNo=14755&serviceNo=5597&page=1&lang=ko), [도움말](https://help.naver.com/service/30029/contents/21344?lang=ko))
- 네이버 메일은 JMAP이나 공개 메일 API를 제공하지 않아 IMAP을 씁니다(2026년 12월 확인).

## Python 판과의 차이

- 검색·초안 목록·정리 미리보기: 25통당 연결 하나씩, 최대 4개를 열어 일괄 FETCH합니다. 연결 하나라도 실패하면 전체가 오류입니다. `save_emails`는 연결 하나로 순서대로 받습니다.
- 쓰기 도구가 없으므로 `NAVER_MAIL_READ_ONLY`는 효과가 없습니다.
- `date_from`/`date_to`는 `DD-Mon-YYYY`만 받습니다. 두 값이 하루 차이면 IMAP `ON`으로 보냅니다.
- 첨부 파일 안의 메일(`message/rfc822` 포함) 본문은 바깥 메일 본문으로 쓰지 않습니다.
- 선언된 charset은 허용 목록(UTF-8, EUC-KR/CP949, ISO-2022-KR, ISO-8859, Windows-125x, 주요 일본어·중국어 등)만 씁니다.
- 목록의 제목·보낸 사람은 1,000자에서, 헤더 조회는 64 KiB에서 자릅니다. 해석할 수 없는 BODYSTRUCTURE는 그 메일만 `has_attachments: null`입니다.
- `save_emails`: 메일당 첨부 200개, 호출당 500 MiB 상한. 반환하는 `files`는 50개까지이며 넘으면 `file_count`가 붙습니다. 저장 표시의 형식은 Python 판과 같아서, 이미 저장한 메일은 다시 저장하지 않습니다. `attachment_N` 이름의 N은 `part_number`입니다.
- 도구에 `readOnlyHint`/`destructiveHint` 주석이 있습니다. 정의되지 않은 인자는 거부합니다.
- 날짜에 `KST` 같은 이름만 있는 시간대는 해석하지 못해 빈 문자열이 될 수 있습니다.

## 버전

[유의적 버전](https://semver.org/lang/ko/)을 따릅니다. `1.0.0` 전에는 도구 이름, 인자, 응답 형식이 바뀔 수 있습니다.

- `0.1.x`: 오류와 보안 수정
- `0.x.0`: 기능 추가, 또는 기존 사용 방법이 달라지는 변경
- `1.0.0`: 도구 이름과 응답 형식을 안정적으로 유지할 수 있을 때

이미 배포한 태그는 옮기거나 다시 쓰지 않습니다.

## 출처와 라이선스

- 원본: [chanmuzi/naver-mail-mcp](https://github.com/chanmuzi/naver-mail-mcp), Copyright (c) 2026 chanmuzi, MIT
- 이 프로젝트도 MIT 라이선스이며, 원본의 저작권 표시와 라이선스 전문을 [LICENSE](LICENSE)에 그대로 두었습니다.
- 네이버와 관련 없는 비공식 프로젝트입니다.
