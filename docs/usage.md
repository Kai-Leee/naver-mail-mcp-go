# 설정과 문제 해결

[README로 돌아가기](../README.md)

## 설정

| 환경변수 | 설명 |
|---|---|
| `NAVER_EMAIL_ADDRESS`, `NAVER_EMAIL_PASSWORD` | 필수. 비밀번호는 네이버 애플리케이션 비밀번호. Windows에서 `cmdkey`로 저장했다면 생략 |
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
| Windows에서 `Missing required environment variables` | `cmdkey /list:naver-mail-mcp`로 자격 증명이 저장됐는지 확인 |

## 알려진 한계

- IMAP 라이브러리 [`go-imap`](https://github.com/emersion/go-imap) v2는 아직 베타입니다. 버전을 고정해 씁니다.
- 휴지통 이동과 폴더 생성은 가짜 서버로만 시험했습니다. 조회, 저장, 읽음 표시, 이동은 실제 네이버 메일함에서 확인했습니다.
- 기본 50MiB를 넘는 메일은 본문이 짧아도 읽을 수 없습니다. `NAVER_MAIL_MAX_MESSAGE_MB`로 늘릴 수 있습니다.
- 네이버는 IMAP을 90일 넘게 쓰지 않거나, 90일 동안 비정상적인 로그인 시도가 이어지면 IMAP 설정을 "사용 안 함"으로 바꿉니다. 갑자기 로그인에 실패하면 메일 환경설정부터 확인하세요. ([네이버 공지](https://help.naver.com/notice/noticeView.help?noticeNo=14755&serviceNo=5597&page=1&lang=ko), [도움말](https://help.naver.com/service/30029/contents/21344?lang=ko))
- 네이버 메일은 JMAP이나 공개 메일 API를 제공하지 않아 IMAP을 씁니다(2026년 12월 확인).
- Windows에서는 저장한 파일의 접근 권한이 상위 폴더를 따릅니다. `NAVER_MAIL_SAVE_DIR`은 본인 사용자 폴더 안으로 정하세요.
- Windows에서는 자동 테스트와 등록, 네이버 서버 연결까지 확인했고, 실제 메일함 로그인은 아직 확인하지 않았습니다.

## 내려받은 파일 확인

릴리스의 `SHA256SUMS`에 적힌 값과 비교합니다.

```sh
curl -fsSL https://github.com/Kai-Leee/naver-mail-mcp-go/releases/latest/download/SHA256SUMS
shasum -a 256 ~/.local/bin/naver-mail-mcp-go
```

`shasum`이 없는 Linux에서는 `sha256sum`을 씁니다.

Windows는 `Get-FileHash "$env:LOCALAPPDATA\Programs\naver-mail-mcp\naver-mail-mcp-go.exe"`를 씁니다.

실행 파일에는 Apple 공증이나 Windows 코드 서명이 없습니다. 브라우저로 받으면 실행이 차단될 수 있으니 README의 `curl` 명령으로 받거나 직접 빌드하세요.

## 업데이트와 삭제

업데이트는 README의 `curl` 다운로드 명령을 다시 실행하고 대화를 새로 열면 됩니다. Windows에서는 실행 중인 파일을 바꿀 수 없으니 Claude와 Codex를 먼저 종료하세요.

삭제할 때는 등록을 지우고, 설치한 파일과 보관한 비밀번호를 지웁니다.

```sh
claude mcp remove -s user naver-mail
claude mcp remove -s user naver-mail-organize
codex mcp remove naver-mail
codex mcp remove naver-mail-organize
```

보관한 비밀번호는 쓰는 환경의 명령 하나로 지웁니다.

**macOS**

```sh
security delete-generic-password -s naver-mail-mcp
```

**Linux**

```sh
rm ~/.config/naver-mail-mcp/password
```

**Windows (PowerShell)**

```powershell
cmdkey /delete:naver-mail-mcp
```
