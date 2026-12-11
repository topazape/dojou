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

UTF-8 の Mozc 互換 TSV を登録できます。各行は読み、表記、品詞、任意のコメントをタブで区切ります。

```sh
dojou dict add project ./project.tsv
dojou dict list
dojou dict sync
dojou dict remove project
dojou dict sync
```

`add` は TSV のコピーを `$XDG_DATA_HOME/dojou/dictionaries/` に保存します。macOS で `XDG_DATA_HOME` が未設定または無効な場合は `~/Library/Application Support/dojou/dictionaries/` を使います。`DOJOU_DICTIONARY_DIR` に絶対パスを指定すると、どちらの設定よりも優先されます。`remove` は登録を削除します。変換への反映は `sync` のタイミングで行います。

`sync` は稼働中の dojou を通じて Mozc を再読み込みします。登録中の TSV から Mozc のユーザー辞書内にある dojou 管理分を再構築し、他の辞書と学習履歴を保持します。

## Git 辞書

リポジトリの ref と TSV のパスを指定して登録します。取得には `git` が必要です。

```sh
dojou dict add team --git https://example.com/team/dictionaries.git --ref refs/heads/main --path terms.tsv
dojou dict update team
dojou dict list
dojou dict sync
```

`--ref` にブランチ、タグ、または完全なコミット ID を指定できます。同じ内容を再現するには、`dict list` の取得済みコミットを指定します。

`update` は取得と検証に成功した場合だけ保存済み TSV を更新します。`dict list` の `fetched` は取得済みのコミット、`applied` は直近の同期で Mozc に反映したコミットです。同期が未実施、失敗、または中断した場合、適用済みコミットを確認できない項目には `-` を表示します。

## テスト

```sh
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 DOJOU_TEST_MOZC=1 go test -count=1 ./...
```

最初のコマンドは Mach メッセージの配置、バイト列の中継、ソケットの権限、二重起動の防止、異常終了後の再起動を検証します。次のコマンドでは登録済みの Mozc LaunchAgent を使い、gRPC 経由で二つのセッションを作って別々の入力を変換します。
