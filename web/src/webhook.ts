// What internal/api accepts for a webhook, in bytes of UTF-8.
const maxURL = 2048
const minSecret = 16
const maxSecret = 512

const size = (text: string) => new TextEncoder().encode(text).length

// urlProblem says what is wrong with the URL, or null. The service has the last word.
export function urlProblem(url: string): string | null {
  if (url === "") return "Isi URL webhook."
  if (size(url) > maxURL) return `URL paling panjang ${maxURL} byte.`
  if (!/^(https:\/\/[^/?#]|http:\/\/(localhost|127\.0\.0\.1)([:/?#]|$))/i.test(url) || !URL.canParse(url)) {
    return "URL harus diawali https://. Alamat http:// hanya untuk localhost dan 127.0.0.1."
  }
  return null
}

export function secretProblem(secret: string): string | null {
  if (secret.trim() === "") return "Isi rahasia. URL dan rahasia selalu disimpan bersama."
  const bytes = size(secret)
  if (bytes < minSecret || bytes > maxSecret) return `Rahasia harus ${minSecret} sampai ${maxSecret} byte, yang ini ${bytes} byte.`
  return null
}
