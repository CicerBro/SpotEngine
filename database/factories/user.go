package factories

import (
	"strings"

	"go.laravel.com/factory"
	"go.laravel.com/str"

	"app/models"
)

var User = factory.New(func(fake *factory.Faker) models.User {
	return models.User{
		Username:    strings.ToLower(fake.Unique().Email()),
		DisplayName: fake.Name(),
		Email:       strings.ToLower(fake.Unique().Email()),
		Password:    new(fake.Password()),
		APIKey:      str.Random(40),
		Active:      true,
	}
})

func Admin(_ *factory.Faker, user *models.User) {
	user.Admin = true
}

func Imported(_ *factory.Faker, user *models.User) {
	user.Password = nil
}
