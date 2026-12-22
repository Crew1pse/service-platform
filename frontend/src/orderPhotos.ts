export const photoLimitBytes = 5 * 1024 * 1024;

export interface OrderPhoto {
  id: number;
  kind: "issue" | "result";
  mime_type: "image/jpeg" | "image/png";
  width: number;
  height: number;
  size_bytes: number;
  created_at: string;
  mine: boolean;
}

export interface PhotoList {
  photos: OrderPhoto[];
  writable: boolean;
  limit: number;
}

export function photoPath(orderId: number, photoId?: number) {
  return "/orders/" + orderId + "/photos" + (photoId === undefined ? "" : "/" + photoId);
}

export function validatePhoto(file: Pick<File, "size" | "type">): string {
  if (!file.size || file.size > photoLimitBytes) return "Выберите фотографию размером до 5 МБ";
  if (file.type && !["image/jpeg", "image/png"].includes(file.type)) return "Поддерживаются только JPEG и PNG";
  return "";
}

export function photoSize(bytes: number) {
  if (bytes < 1024 * 1024) return Math.max(1, Math.round(bytes / 1024)) + " КБ";
  return (bytes / (1024 * 1024)).toLocaleString("ru-RU", { maximumFractionDigits: 1 }) + " МБ";
}
