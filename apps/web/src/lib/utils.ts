import { clsx, type ClassValue } from 'clsx';
import { twMerge } from 'tailwind-merge';

/*
 * После объединения условных классов устраняем конфликты Tailwind.
 * Классы вызывающего компонента передаются последними и могут корректно
 * переопределить базовые стили, например отступы или цвет кнопки.
 */
export function cn(...inputs: ClassValue[]): string {
  return twMerge(clsx(inputs));
}
