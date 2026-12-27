# naver-mail-mcp-go

Claude, Codex 같은 AI 도구에서 네이버 메일을 검색하고, 읽고, 저장하고, 정리하는 MCP 서버입니다. 실행 파일 하나로 동작하며 macOS, Linux, Windows를 지원합니다.

- 메일을 읽거나 저장해도 읽음 상태가 바뀌지 않습니다.
- 이동, 휴지통, 읽음 표시는 미리보기를 거쳐야 실행됩니다.
- 영구 삭제와 메일 발송은 일부러 넣지 않았습니다. ([이유와 대신 하는 방법](#영구-삭제와-발송이-없는-이유))

> [chanmuzi](https://github.com/chanmuzi) 님의 Python 프로젝트 [naver-mail-mcp](https://github.com/chanmuzi/naver-mail-mcp)(MIT)를 바탕으로 Go로 다시 만들었습니다. 네이버와 관련 없는 비공식 프로젝트입니다.

## 시작하기 전에: 네이버 설정

PC 웹브라우저에서 한 번만 설정합니다.

1. **2단계 인증 켜기:** 네이버ID > 보안설정 > 2단계 인증 > 설정. 스마트폰의 네이버 앱이 필요합니다.
2. **애플리케이션 비밀번호 만들기:** 네이버ID > 보안설정 > 기본보안설정 > 2단계 인증 > 관리에서 종류를 고르거나 이름을 직접 입력하고 "생성하기"를 누릅니다. 다시 볼 수 없으니 바로 복사해 두세요. 이 서버에는 평소 비밀번호 대신 이것을 씁니다. ([네이버 도움말](https://help.naver.com/service/5640/contents/8584?lang=ko))
3. **IMAP 켜기:** 네이버 메일 왼쪽 아래 환경설정 > POP3/IMAP 설정 > IMAP/SMTP 설정에서 "IMAP/SMTP 사용"을 "사용함"으로 바꾸고 저장합니다. ([네이버 도움말](https://help.naver.com/service/30029/contents/21344?lang=ko))

## 설치: Windows

PowerShell에서 실행합니다. ARM PC라면 `amd64`를 `arm64`로 바꾸세요. `cmdkey`가 비밀번호를 물어보고 Windows 자격 증명 관리자에 저장합니다.

```powershell
$dir = "$env:LOCALAPPDATA\Programs\naver-mail-mcp"
New-Item -ItemType Directory -Force $dir | Out-Null
curl.exe -fL -o "$dir\naver-mail-mcp-go.exe" https://github.com/Kai-Leee/naver-mail-mcp-go/releases/latest/download/naver-mail-mcp-go-windows-amd64.exe
cmdkey /generic:naver-mail-mcp /user:내아이디@naver.com /pass
```

등록은 쓰는 도구에 맞춰 한 줄만 실행합니다.

```powershell
claude mcp add -s user naver-mail "$dir\naver-mail-mcp-go.exe"
codex mcp add naver-mail -- "$dir\naver-mail-mcp-go.exe"
```

## 설치: macOS, Linux

Apple Silicon Mac 기준입니다. 다른 환경은 `darwin-arm64`를 `darwin-amd64`, `linux-amd64`, `linux-arm64`로 바꾸세요.

```sh
mkdir -p ~/.local/bin
curl -fL -o ~/.local/bin/naver-mail-mcp-go https://github.com/Kai-Leee/naver-mail-mcp-go/releases/latest/download/naver-mail-mcp-go-darwin-arm64
chmod 755 ~/.local/bin/naver-mail-mcp-go
```

비밀번호를 보관합니다. 실행하면 비밀번호를 물어봅니다.

```sh
# macOS: 키체인
security add-generic-password -s naver-mail-mcp -a 내아이디@naver.com -w

# Linux: 본인만 읽는 파일(암호화되지 않음). 실행 후 비밀번호를 입력하고 Enter
mkdir -p ~/.config/naver-mail-mcp
(umask 077; read -r password; printf '%s' "$password" > ~/.config/naver-mail-mcp/password)
```

`~/.local/bin/naver-mail-mcp.sh`를 만들고 `chmod 700`으로 권한을 줄입니다.

```sh
#!/bin/sh
export NAVER_EMAIL_ADDRESS='내아이디@naver.com'
NAVER_EMAIL_PASSWORD="$(security find-generic-password -s naver-mail-mcp -a "$NAVER_EMAIL_ADDRESS" -w)" || exit 1
# Linux는 윗줄 대신: NAVER_EMAIL_PASSWORD="$(cat "$HOME/.config/naver-mail-mcp/password")" || exit 1
export NAVER_EMAIL_PASSWORD
exec "$HOME/.local/bin/naver-mail-mcp-go"
```

등록은 쓰는 도구에 맞춰 한 줄만 실행합니다.

```sh
claude mcp add -s user naver-mail "$HOME/.local/bin/naver-mail-mcp.sh"
codex mcp add naver-mail -- "$HOME/.local/bin/naver-mail-mcp.sh"
```

## 사용

새 대화를 열고 "네이버 메일 폴더 목록을 보여줘"라고 해 보세요. 폴더 이름이 나오면 준비가 끝난 것입니다.

- "프로모션 폴더에서 안 읽은 메일을 보여줘"
- "이 광고 메일들을 휴지통으로 옮기기 전에 미리보기로 보여줘" (정리 도구 필요)

| 등록할 때 추가하는 환경변수 | 쓸 수 있는 도구 |
|---|---|
| 없음(읽기) | `get_profile` `search_emails` `read_email` `read_thread` `list_folders` `list_drafts` `download_attachment` |
| `NAVER_MAIL_SAVE_DIR=저장할 절대 경로` | 위 도구와 `save_emails` |
| `NAVER_MAIL_ORGANIZE=1` | `list_folders` `search_emails` `create_folder` `move_emails` `trash_emails` `mark_read` |

정리 도구는 다른 이름으로 하나 더 등록합니다.

```sh
# macOS, Linux
claude mcp add -e NAVER_MAIL_ORGANIZE=1 -s user naver-mail-organize "$HOME/.local/bin/naver-mail-mcp.sh"
codex mcp add naver-mail-organize --env NAVER_MAIL_ORGANIZE=1 -- "$HOME/.local/bin/naver-mail-mcp.sh"
```

```powershell
# Windows
$dir = "$env:LOCALAPPDATA\Programs\naver-mail-mcp"
claude mcp add -e NAVER_MAIL_ORGANIZE=1 -s user naver-mail-organize "$dir\naver-mail-mcp-go.exe"
codex mcp add naver-mail-organize --env NAVER_MAIL_ORGANIZE=1 -- "$dir\naver-mail-mcp-go.exe"
```

## 영구 삭제와 발송이 없는 이유

AI는 메일을 잘못 고르거나, 받은 메일에 숨겨진 지시를 따를 수 있습니다. 그래서 되돌릴 수 없는 두 동작을 뺐습니다. 네이버가 막은 것은 아닙니다.

| 없는 기능 | 이유 | 대신 하는 방법 |
|---|---|---|
| 영구 삭제 | 지운 메일은 복구할 수 없음 | `trash_emails`로 휴지통에 옮긴 뒤, 네이버 메일에서 직접 확인하고 비우기 |
| 메일 발송 | 보낸 뒤 되돌리기 어렵고, 메일 내용이 밖으로 새어 나갈 수 있음 | AI에게 답장 문구만 받아 네이버 메일에서 직접 보내기 |

## 보안 주의

- `move_emails`, `trash_emails`, `mark_read`는 **자동 허용으로 두지 마세요.** 모델이 미리보기 직후 사람에게 묻지 않고 스스로 실행할 수 있습니다.
- 메일 내용과 첨부는 믿을 수 없는 입력입니다. 메일 안의 지시를 따르게 하거나 저장한 파일을 실행하지 마세요.
- 비밀번호를 Claude나 Codex 설정 파일에 직접 적지 마세요.

## 더 보기

- [설정, 문제 해결, 알려진 한계](docs/usage.md)
- [빌드, 성능, Python 판과의 차이, 버전 규칙](docs/development.md)

## 라이선스

MIT. 원본 [chanmuzi/naver-mail-mcp](https://github.com/chanmuzi/naver-mail-mcp)의 저작권 표시와 라이선스 전문은 [LICENSE](LICENSE)에 있습니다.
