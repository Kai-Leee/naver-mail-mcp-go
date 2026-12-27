# 개발 문서

[README로 돌아가기](../README.md)

## 빌드, 테스트, 배포

```sh
go build -trimpath -o naver-mail-mcp-go ./cmd/naver-mail-mcp-go
go vet ./... && go test -race ./...
```

`go.mod`가 Go 1.27.5를 지정하므로, 더 낮은 버전이 깔려 있으면 자동으로 받아 씁니다. 테스트는 로컬 가짜 IMAP 서버만 써서 실제 계정이 필요 없습니다.

`v0.1.0`처럼 태그를 올리면 GitHub Actions가 테스트와 취약점 검사를 거쳐 실행 파일 6개와 `SHA256SUMS`를 릴리스에 올립니다. 로컬에서는 `./build.sh`로 같은 구성을 만듭니다.

## 폴더 구조

```text
cmd/naver-mail-mcp-go/   실행 파일의 시작점
internal/server/         MCP 도구, IMAP 연결, 메일 해석, 테스트
docs/                    사용·개발 문서
build.sh                 6개 환경용 실행 파일 만들기
```

## 성능

2026년 12월 24일에 Apple Silicon Mac 한 대에서 실제 네이버 메일함으로 쟀습니다. 네트워크와 서버 상태에 따라 달라집니다.

| | 기존 Python 서버(보안 수정본) | 이 서버 |
|---|---|---|
| 메일 100통 목록 조회 | 10.8~13.2초 | 1.8~2.1초 |
| 켜지는 시간(5회 중간값) | 398ms | 14ms |
| 대기 중 메모리 | 57MB | 15MB |

조회 속도의 차이는 언어보다 동시 접속에서 나옵니다. Python도 접속 4개로 요청하면 비슷한 속도가 나왔습니다.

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
