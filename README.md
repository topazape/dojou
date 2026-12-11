# dojou

dojou は macOS 上で動く日本語入力用の変換サービスです。Unix ドメインソケットで gRPC リクエストを受信し、Mozc Adapter が Mach IPC で Mozc Server に接続します。

## 動作環境

Apple Silicon Mac が必要です。[mozc-server-macos の手順](https://github.com/topazape/mozc-server-macos) に従って、Mozc の LaunchAgent を登録してください。Mozc と dojou は同じログインユーザーで起動します。

## Homebrew でインストールして起動する

```sh
brew install --HEAD topazape/tap/dojou
brew services start dojou
```

再起動するには `brew services restart dojou`、停止するには `brew services stop dojou` を実行します。

## ソースからビルドして起動する

Go 1.27.5 以降を用意してください。リポジトリのルートで次を実行すると、dojou がフォアグラウンドで起動します。

```sh
CGO_ENABLED=0 go build -o /tmp/dojou ./cmd/dojou
/tmp/dojou serve
```

## クライアントからの接続

接続先は `unix:///tmp/dojou-<UID>/mozc.sock` です。`<UID>` は `id -u` で確認できます。ディレクトリの権限は `0700`、ソケットは `0600` です。

通常の入力には [Common Conversion API](api/conversion.proto) の `dojou.ime.v1.InputMethod` を使います。`Open` で入力コンテキストを取得し、`Apply` で打鍵・確定・リセットを送信し、`Close` で閉じます。有効なコンテキストは一つです。確定文字列は応答順に一度だけ挿入してから表示を更新します。

Mozc 設定と学習履歴の管理には [Mozc 専用 API](api/mozc.proto) の `/dojou.mozc.v1.Mozc/Call` に、シリアライズした Mozc の `commands.Input` を `google.protobuf.BytesValue.value` に入れて送信します。応答の `value` に入るのは、Mozc の `commands.Output` のバイト列です。Mozc のエラーコードは `Output` に含まれ、Mach IPC の通信エラーは gRPC ステータスで返ります。ペイロードの上限は送受信ともに 16 MiB です。

Mozc 専用 API で変換セッションを使用するクライアントは `CREATE_SESSION` で取得した ID を後続の操作に渡し、使い終えたら `DELETE_SESSION` を送信します。タイムアウトまでに応答が届かなくても、Mozc が操作を処理している場合があります。dojou はリクエストを自動で再送せず、入力や変換結果をログに出力しません。

## 変換設定

`dojou serve` は起動時に `$XDG_CONFIG_HOME/dojou/config.toml` を読み込みます。デーモンの起動環境で `XDG_CONFIG_HOME` が未設定または相対パスの場合、macOS の既定は `~/Library/Application Support/dojou/config.toml` です。ファイルがなければ、親ディレクトリと次の既定設定を作成します。

```toml
engine = "mozc"

[engines.mozc]
live_conversion = false
```

現在選べるエンジンは `mozc` です。入力中に変換結果を表示するには `live_conversion = true` に変更し、dojou を再起動します。Homebrew 版では `brew services restart dojou` を使います。既存のファイルは読み込みのみで、省略した項目には実行時の既定値を使います。

Yanagi v0.4.0 と組み合わせて利用している場合は、先に Yanagi を設定 RPC を使わない版へ更新し、続いて dojou を更新してください。

## ローカル辞書

`dojou dict` の全コマンドは稼働中の dojou に接続します。同じ Unix ソケット上の [辞書管理 gRPC API](api/dictionary.proto) を使用します。

UTF-8 の Mozc 互換 TSV を登録できます。各行は読み、表記、品詞、任意のコメントをタブで区切ります。

```sh
dojou dict add project ./project.tsv
dojou dict list
dojou dict sync
dojou dict remove project
dojou dict sync
```

`add` は CLI が開いた TSV をデーモンへ分割送信し、コピーを保存します。TSV 全体の上限は 512 MiB です。`remove` で登録を削除し、`sync` で変換に反映します。

保存先は、デーモンが起動時に環境変数から決めます。

1. `DOJOU_DICTIONARY_DIR` の絶対パス
2. `$XDG_DATA_HOME/dojou/dictionaries/`
3. macOS の既定値 `~/Library/Application Support/dojou/dictionaries/`

`dict list` はデーモンが使っている保存先を標準エラー出力に表示します。以前の CLI で XDG 配下に登録していた辞書を引き継ぐには、Homebrew の `$HOMEBREW_USER_CONFIG_HOME/services/dojou.env`（既定は `~/.homebrew/services/dojou.env`）に次の形式で保存先を指定し、ログインユーザーで `brew services restart dojou` を実行します。

```dotenv
DOJOU_DICTIONARY_DIR=/Users/yourname/.local/share/dojou/dictionaries
```

パスは実際の絶対パスに置き換えてください。

`sync` は稼働中の dojou を通じて Mozc を再読み込みします。登録中の TSV から Mozc のユーザー辞書内にある dojou 管理分を再構築し、他の辞書と学習履歴を保持します。

## Git 辞書

リポジトリの ref と TSV のパスを指定して登録します。取得には dojou デーモンの実行環境で `git` が必要です。認証が必要な場合は、デーモンの実行環境で利用できる認証方法を使います。

```sh
dojou dict add team --git https://example.com/team/dictionaries.git --ref refs/heads/main --path terms.tsv
dojou dict update team
dojou dict list
dojou dict sync
```

`--ref` にブランチ、タグ、または完全なコミット ID を指定できます。同じ内容を再現するには、`dict list` の取得済みコミットを指定します。

`update` は取得と検証に成功した場合だけ保存済み TSV を更新します。`dict list` の `fetched` は取得済みのコミット、`applied` は直近の同期で Mozc に反映したコミットです。同期が未実施、失敗、または中断した場合、適用済みコミットを確認できない項目には `-` を表示します。適用記録は Mozc プロファイルに保存されます。旧バージョンからの更新直後は、次回の `sync` で適用状態を記録します。

## テスト

```sh
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 DOJOU_TEST_MOZC=1 go test -count=1 ./...
```

最初のコマンドは Mach メッセージの配置、バイト列の中継、ソケットの権限、二重起動の防止、異常終了後の再起動を検証します。次のコマンドでは登録済みの Mozc LaunchAgent を使い、gRPC 経由で二つのセッションを作って別々の入力を変換します。

### Protobuf の生成

共通スキーマを変更したら、dojou のルートから Go バインディングと隣接する Yanagi チェックアウトの Swift バインディングを更新します。必要なツールは `protoc`、`protoc-gen-go`、`protoc-gen-go-grpc`、`protoc-gen-swift` です。

```sh
protoc -I api --go_out=. --go_opt=module=github.com/topazape/dojou \
  --go-grpc_out=. --go-grpc_opt=module=github.com/topazape/dojou conversion.proto
protoc -I api --swift_out=../yanagi/app/Sources/YanagiConversionProto \
  --swift_opt=Visibility=Public conversion.proto
```

Mozc Adapter 内部の Go 型は、Yanagi の `scripts/fetch-mozc-proto.sh` と同じ Mozc リビジョン（`2b9916deb8204f121a91e6ddad7bf88f0567d706`）のスキーマから生成しています。Yanagi 側でスキーマを取得した後、dojou のルートから実行します。

```bash
args=()
for name in commands candidate_window config engine_builder; do
  args+=("--go_opt=Mprotocol/$name.proto=github.com/topazape/dojou/internal/adapter/mozc/wire;wire")
done
protoc -I ../yanagi/app/.mozc-proto --go_out=. --go_opt=module=github.com/topazape/dojou \
  "${args[@]}" protocol/{commands,candidate_window,config,engine_builder}.proto
```

## ライセンス

dojou 本体は [MIT License](LICENSE) です。Mozc のスキーマから生成した Go コードには [BSD 3-Clause ライセンス](LICENSE-Mozc) が適用されます。dojou のバイナリを配布する際は、配布物または付属文書に `LICENSE-Mozc` を同梱してください。
