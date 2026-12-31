package commands

import laravel "go.laravel.com"

var All = []laravel.Command{
	&CreateAdmin{}, &PromoteAdmin{}, &ImportSpotwebUsers{}, &ResetUserTwoFactor{}, &LinkExternalUser{},
	&Retrieve{}, &RetrieveReports{}, &Enrich{}, &RecheckGlobalModeration{}, &ImportLists{},
	&Precache{}, &PruneCache{}, &PruneDownloadHistory{},
}
