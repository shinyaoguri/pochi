// 最初の例は静的 HTML でも読めるようにし、操作できる時だけ切り替えボタンを出す。
export function choices(group: HTMLElement, select: (button: HTMLButtonElement) => void) {
  const buttons = group.querySelectorAll("button");
  for (const button of buttons) {
    button.addEventListener("click", () => {
      for (const option of buttons) {
        option.setAttribute("aria-pressed", String(option === button));
      }
      select(button);
    });
  }
  group.hidden = false;
}
