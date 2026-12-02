# 0009. v1 の認証は GitHub App だけにする

## 状態

採用 (2026-12-02)。[0004](0004-github-app-authentication.md) のうち、fine-grained PAT にも対応する部分を置き換える。「個人利用もこの経路で賄う」は [0010](0010-org-runners-only-in-v1.md) で成り立たなくなった

## 文脈

[0004](0004-github-app-authentication.md) では GitHub App を既定にしつつ、お試し・個人利用のために fine-grained PAT も使えるようにした。
しかし認証の経路が 2 本になると、トークンの取得・更新・権限不足の扱い・`pochi doctor` の警告がそれぞれ 2 通りずつ要る。
pochi は軽量・単純を優先したい。

## 決定

- **v1 で対応する認証は GitHub App だけにする。** 個人アカウントでも App は作れるので、個人利用もこの経路で賄う
- PAT への対応は、要望が出たら足す (その時に新しい ADR を書く)

## 影響

- 認証まわりのコードと検査が 1 系統で済む
- お試しでも `pochi app create` から始める必要がある。manifest フローで手順を短く保つ
