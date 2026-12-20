/*
 * Отдельный интервал периодического сканирования каталога скачанных файлов.
 * 0 отключает автоматическое сканирование. Существующие настройки и данные не изменяются.
 */
ALTER TABLE `app_settings` ADD `downloads_scan_interval_seconds` integer DEFAULT 300 NOT NULL;
