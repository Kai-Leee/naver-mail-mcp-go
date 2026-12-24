# naver-mail-mcp-go

네이버 메일 MCP 서버(stdio, IMAP)의 Go 구현입니다. Python 판 `naver-mail-mcp`를 다시 작성했고, 검색과 미리보기를 병렬·일괄 FETCH로 처리합니다.

**메일 작성·발송 기능(`create_draft`, `send_email`)은 없습니다.** SMTP 코드 자체가 없습니다.

## 도구

| 모드 | 도구 |
|---|---|
| 기본(읽기) | `get_profile` `search_emails` `read_email` `read_thread` `list_folders` `list_drafts` `download_attachment` |
| `NAVER_MAIL_SAVE_DIR` 설정 | 위 + `save_emails` |
| `NAVER_MAIL_ORGANIZE=1` | `list_folders` `search_emails` `create_folder` `move_emails` `trash_emails` `mark_read` |

읽기는 `EXAMINE`과 `BODY.PEEK`만 써서 읽음 상태를 바꾸지 않습니다. 영구 삭제 도구는 없고, UID 없는 `EXPUNGE`와 `CLOSE`를 보내지 않습니다.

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

## 빌드와 테스트

```sh
go build -trimpath -o naver-mail-mcp-go .
go vet ./... && go test -race ./...
```

`go.mod`가 Go 1.27.5를 지정하므로 더 낮은 버전이 깔려 있으면 자동으로 받아 씁니다. macOS와 Linux만 지원합니다(Windows는 빌드되지 않음).

배포: `v0.1.0`처럼 태그를 올리면 GitHub Actions가 테스트와 취약점 검사를 거쳐 바이너리 4종과 `SHA256SUMS`를 릴리스에 올립니다. 로컬에서는 `./build.sh`로 같은 파일을 만듭니다. macOS 바이너리는 Apple 공증을 받지 않았으므로, 브라우저로 받으면 실행이 차단될 수 있습니다.

테스트는 로컬 가짜 IMAP 서버만 씁니다. 실제 계정이 필요 없습니다.

MCP 클라이언트에는 빌드한 바이너리의 절대 경로를 `command`로 등록하고, 위 환경변수를 `env`로 넘기세요.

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

## 라이선스

MIT. 원저작권 고지는 `LICENSE`에 있습니다.
