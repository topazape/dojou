# dojou

dojou は macOS 上で動く Mozc の IPC プロキシです。Unix ドメインソケットで gRPC リクエストを受信し、Mach IPC で Mozc Server に転送して、その応答を返します。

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

[API 定義](api/mozc.proto) の `/dojou.mozc.v1.Mozc/Call` に、シリアライズした Mozc の `commands.Input` を `google.protobuf.BytesValue.value` に入れて送信します。応答の `value` に入るのは、Mozc の `commands.Output` のバイト列です。Mozc のエラーコードは `Output` に含まれ、Mach IPC の通信エラーは gRPC ステータスで返ります。ペイロードの上限は送受信ともに 16 MiB です。

クライアントは `CREATE_SESSION` で取得した ID を後続の操作に渡し、使い終えたら `DELETE_SESSION` を送信します。タイムアウトまでに応答が届かなくても、Mozc が操作を処理している場合があります。dojou はリクエストを自動で再送せず、入力や変換結果をログに出力しません。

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
