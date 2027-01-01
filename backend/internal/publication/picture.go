package publication

import "errors"

// Mercado Libre Global Selling lists a 10 MB limit per product picture.
// Use decimal MB; retained private originals have their own storage limit.
// https://global-selling.mercadolibre.com/devsite/api-docs/pictures
const MaxPictureBytes = 10_000_000

var ErrPictureTooLarge = errors.New("product picture exceeds 10 MB")
