// 触れた (クリックした) 子が、しばらく足を止めて向き直る。この画面だけの反応で、ほかの画面には送らない (ADR-0071)。
const SECONDS = 2.5;

export function createGreetings() {
  const looks = new Map(); // マシン ID → { face, left }
  return {
    // face は向き直る側 (1 は右、-1 は左)。応えている間に触れ直すと、そこから数え直す
    greet(id, face) {
      looks.set(id, { face, left: SECONDS });
    },
    // 向き直る側を返す。応えていなければ undefined。仕事が入った子・休めない状態の子は、その場で切り上げる
    step({ id, connected, state, jobs }, dt) {
      const look = looks.get(id);
      if (!look) return undefined;
      if (!connected || state !== "idle" || jobs || look.left <= 0) {
        looks.delete(id);
        return undefined;
      }
      look.left -= dt;
      return look.face;
    },
  };
}
