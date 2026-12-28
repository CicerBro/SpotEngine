package commands

import laravel "go.laravel.com"

var All = []laravel.Command{
	&CreateAdmin{}, &PromoteAdmin{}, &ImportSpotwebUsers{}, &ResetUserTwoFactor{},
	&Retrieve{}, &Enrich{}, &ImportLists{},
	&Precache{}, &PruneCache{}, &PruneDownloadHistory{},
}
