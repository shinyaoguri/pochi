package jobhook

// hook とその版をまたぐ約束 (docs/decisions/0061)。
//
// hook のスクリプトは init かランナーの追加のときにしか書き直されず、pochi 本体の更新 (更新ジョブの `pochi install`) では書き直されない。
// だから、置いてある hook は、置いたときの版の書き方のまま、新しい版の pochi を呼ぶ。ジョブの実行中に本体を入れ替えると、
// 開始の hook と終了の hook が別の版の pochi を呼ぶこともある。

// Contract は、hook が pochi を呼ぶ形の番号。
//
// 1: `<pochi> job-clean started|completed` を、ジョブのユーザーとして、標準入力を閉じて呼ぶ。pochi が読む環境変数は RUNNER_NAME と
// GITHUB_WORKSPACE だけ。終了コードは、0 が片付けた、1 が片付けられなかった、2 が引数を受け付けない (hook は「版が合わない」と表示する)。
// 1 回の呼び出しは、前の呼び出しが残したものを当てにしない (片付けは pochi 自身の印を残さず、木をその版の初期状態に戻すだけ)。
const Contract = 1

// AcceptedContracts は、この版の `pochi job-clean` が受け付ける呼び出しの形。
// 呼び出しの形を変える版は、番号を足す。古い形を受け付けなくなるなら、その番号を外す。
// 外した版は、ジョブの実行中には入れない (更新ジョブと pochi setup が、いま動いている版の一覧を全部含むかで見分ける)。
var AcceptedContracts = []int{Contract}
