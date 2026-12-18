package downloads

import (
	"errors"
	"fmt"
	"syscall"
)

/*
 * Ошибки нехватки места и прав на файловой системе должны иметь стабильный
 * код и понятное действие для пользователя. Операция импорта при этом
 * остаётся в состоянии ошибки с сохранёнными данными и может быть повторена
 * после устранения причины.
 */
func mapFileError(err error) error {
	if err == nil {
		return nil
	}
	var public *Error
	if errors.As(err, &public) {
		return err
	}
	switch {
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return fmt.Errorf("%w: %v", &Error{
			"DOWNLOADS_NO_SPACE",
			"На диске загрузок или медиатеки недостаточно свободного места. Данные сохранены; освободите место и повторите операцию.",
			507,
		}, err)
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return fmt.Errorf("%w: %v", &Error{
			"DOWNLOADS_ACCESS_DENIED",
			"Недостаточно прав для доступа к каталогам загрузок или медиатеки. Проверьте права, UMask и общую группу ReelShelf и Transmission.",
			403,
		}, err)
	default:
		return err
	}
}
