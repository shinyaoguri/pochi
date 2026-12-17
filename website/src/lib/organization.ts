// シェルに貼り付ける引数には Organization 名だけを許す。
export function organization(value: string): string | null {
  const name = value.trim();
  return /^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}$/.test(name) && !name.endsWith("-") && !name.includes("--")
    ? name
    : null;
}
