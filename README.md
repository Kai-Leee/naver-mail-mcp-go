# naver-mail-mcp-go

**Naver Mail MCP server for Claude and Codex.** Search, read, save and organize your mail. Single binary for macOS, Linux and Windows.

네이버 메일을 AI 도구에서 검색하고, 읽고, 저장하고, 정리하는 MCP 서버입니다.

- **읽음 상태 유지:** 메일을 읽거나 저장해도 바뀌지 않습니다.
- **미리보기 후 실행:** 이동, 휴지통, 읽음 표시에 적용됩니다.
- **영구 삭제·발송 없음:** 되돌릴 수 없어 일부러 뺐습니다. ([대신 하는 방법](#영구-삭제와-발송이-없는-이유))

## Quick Start

### 1. 네이버 설정

PC 웹브라우저에서 한 번만 합니다.

| 할 일 | 위치 |
|---|---|
| 2단계 인증 켜기 | 네이버ID > 보안설정 > 2단계 인증 > 설정 |
| [애플리케이션 비밀번호](https://help.naver.com/service/5640/contents/8584?lang=ko) 만들기 | 네이버ID > 보안설정 > 기본보안설정 > 2단계 인증 > 관리 |
| [IMAP](https://help.naver.com/service/30029/contents/21344?lang=ko) 켜기 | 네이버 메일 > 환경설정 > POP3/IMAP 설정 > IMAP/SMTP 설정 > "사용함" |

애플리케이션 비밀번호는 다시 볼 수 없으니 바로 복사해 두세요. 평소 비밀번호로는 접속할 수 없습니다.

### 2. Download

CPU 종류는 명령이 알아서 고릅니다.

**macOS / Linux**

```sh
os=$(uname -s | tr '[:upper:]' '[:lower:]')
arch=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
mkdir -p ~/.local/bin
curl -fL -o ~/.local/bin/naver-mail-mcp-go "https://github.com/Kai-Leee/naver-mail-mcp-go/releases/latest/download/naver-mail-mcp-go-$os-$arch"
chmod 755 ~/.local/bin/naver-mail-mcp-go
```

**Windows (PowerShell)**

```powershell
$dir = "$env:LOCALAPPDATA\Programs\naver-mail-mcp"
$arch = $env:PROCESSOR_ARCHITECTURE.ToLower()
New-Item -ItemType Directory -Force $dir | Out-Null
curl.exe -fL -o "$dir\naver-mail-mcp-go.exe" "https://github.com/Kai-Leee/naver-mail-mcp-go/releases/latest/download/naver-mail-mcp-go-windows-$arch.exe"
```

### 3. 비밀번호 저장

**내 환경 하나만** 따라 하세요. `내아이디`를 바꿔 실행하면 마지막에 애플리케이션 비밀번호를 입력합니다.

<details>
<summary><b>macOS</b>: 키체인</summary>

```sh
email=내아이디@naver.com
cat > ~/.local/bin/naver-mail-mcp.sh <<EOF
#!/bin/sh
export NAVER_EMAIL_ADDRESS='$email'
NAVER_EMAIL_PASSWORD="\$(security find-generic-password -s naver-mail-mcp -a '$email' -w)" || exit 1
export NAVER_EMAIL_PASSWORD
exec "$HOME/.local/bin/naver-mail-mcp-go"
EOF
chmod 700 ~/.local/bin/naver-mail-mcp.sh
security add-generic-password -U -s naver-mail-mcp -a "$email" -w
```

</details>

<details>
<summary><b>Linux</b>: 본인만 읽는 파일(암호화되지 않음)</summary>

```sh
email=내아이디@naver.com
mkdir -p ~/.config/naver-mail-mcp
cat > ~/.local/bin/naver-mail-mcp.sh <<EOF
#!/bin/sh
export NAVER_EMAIL_ADDRESS='$email'
NAVER_EMAIL_PASSWORD="\$(cat "$HOME/.config/naver-mail-mcp/password")" || exit 1
export NAVER_EMAIL_PASSWORD
exec "$HOME/.local/bin/naver-mail-mcp-go"
EOF
chmod 700 ~/.local/bin/naver-mail-mcp.sh
(umask 077; read -r password; printf '%s' "$password" > ~/.config/naver-mail-mcp/password)
```

</details>

<details>
<summary><b>Windows</b>: 자격 증명 관리자</summary>

```powershell
cmdkey /generic:naver-mail-mcp /user:내아이디@naver.com /pass
```

</details>

### 4. AI 도구에 등록

쓰는 도구에 맞춰 한 줄만 실행합니다. `claude`는 Claude Code, `codex`는 Codex입니다.

**macOS / Linux**

```sh
claude mcp add -s user naver-mail "$HOME/.local/bin/naver-mail-mcp.sh"
```

```sh
codex mcp add naver-mail -- "$HOME/.local/bin/naver-mail-mcp.sh"
```

**Windows (PowerShell)**

```powershell
claude mcp add -s user naver-mail "$env:LOCALAPPDATA\Programs\naver-mail-mcp\naver-mail-mcp-go.exe"
```

```powershell
codex mcp add naver-mail -- "$env:LOCALAPPDATA\Programs\naver-mail-mcp\naver-mail-mcp-go.exe"
```

새 대화에서 "네이버 메일 폴더 목록을 보여줘"라고 했을 때 폴더 이름이 나오면 끝입니다.

## Tools

| 하고 싶은 일 | 이렇게 말하기 | 도구 | 켜는 방법 |
|---|---|---|---|
| 검색·읽기 | "프로모션 폴더에서 안 읽은 메일을 보여줘" | `search_emails` `read_email` `read_thread` `list_folders` `list_drafts` `get_profile` `download_attachment` | 기본 |
| 내 컴퓨터에 저장 | "이 메일을 첨부까지 저장해 줘" | `save_emails` | `NAVER_MAIL_SAVE_DIR=절대 경로` |
| 정리 | "이 광고 메일들을 휴지통으로 옮기기 전에 미리보기로 보여줘" | `create_folder` `move_emails` `trash_emails` `mark_read` | `NAVER_MAIL_ORGANIZE=1` |

저장은 [환경변수](docs/usage.md)를 추가해 등록합니다. 정리는 아래처럼 **다른 이름으로 하나 더** 등록합니다.

<details>
<summary><b>정리 도구 등록 명령</b></summary>

**macOS / Linux**

```sh
claude mcp add -e NAVER_MAIL_ORGANIZE=1 -s user naver-mail-organize "$HOME/.local/bin/naver-mail-mcp.sh"
```

```sh
codex mcp add naver-mail-organize --env NAVER_MAIL_ORGANIZE=1 -- "$HOME/.local/bin/naver-mail-mcp.sh"
```

**Windows (PowerShell)**

```powershell
claude mcp add -e NAVER_MAIL_ORGANIZE=1 -s user naver-mail-organize "$env:LOCALAPPDATA\Programs\naver-mail-mcp\naver-mail-mcp-go.exe"
```

```powershell
codex mcp add naver-mail-organize --env NAVER_MAIL_ORGANIZE=1 -- "$env:LOCALAPPDATA\Programs\naver-mail-mcp\naver-mail-mcp-go.exe"
```

</details>

## 영구 삭제와 발송이 없는 이유

AI는 메일을 잘못 고르거나, 받은 메일에 숨겨진 지시를 따를 수 있습니다. 그래서 되돌릴 수 없는 두 동작을 뺐습니다. 네이버가 막은 것은 아닙니다.

| 없는 기능 | 이유 | 대신 하는 방법 |
|---|---|---|
| 영구 삭제 | 지운 메일은 복구할 수 없음 | `trash_emails`로 휴지통에 옮긴 뒤, 네이버 메일에서 직접 확인하고 비우기 |
| 메일 발송 | 보낸 뒤 되돌리기 어렵고, 메일 내용이 밖으로 새어 나갈 수 있음 | AI에게 답장 문구만 받아 네이버 메일에서 직접 보내기 |

## Security

- `move_emails`, `trash_emails`, `mark_read`는 **자동 허용으로 두지 마세요.** 모델이 미리보기 직후 사람에게 묻지 않고 스스로 실행할 수 있습니다.
- 메일 내용과 첨부는 믿을 수 없는 입력입니다. 메일 안의 지시를 따르게 하거나 저장한 파일을 실행하지 마세요.
- 비밀번호를 Claude나 Codex 설정 파일에 직접 적지 마세요.

## Docs

- [설정, 문제 해결, 알려진 한계](docs/usage.md)
- [빌드, 성능, Python 판과의 차이, 버전 규칙](docs/development.md)

## License

MIT. [chanmuzi](https://github.com/chanmuzi) 님의 Python 프로젝트 [naver-mail-mcp](https://github.com/chanmuzi/naver-mail-mcp)(MIT)를 바탕으로 Go로 다시 만들었습니다. 저작권 표시와 전문은 [LICENSE](LICENSE)에 있습니다. 네이버와 관련 없는 비공식 프로젝트입니다.
