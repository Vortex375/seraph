// Copyright © 2024 Benjamin Schmitz

// This file is part of Seraph <https://github.com/Vortex375/seraph>.

// Seraph is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License
// as published by the Free Software Foundation,
// either version 3 of the License, or (at your option)
// any later version.

// Seraph is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.

// You should have received a copy of the GNU Affero General Public License
// along with Seraph.  If not, see <http://www.gnu.org/licenses/>.

package main

import (
	"github.com/spf13/viper"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.uber.org/fx"
	"umbasa.net/seraph/api-gateway/agents"
	"umbasa.net/seraph/api-gateway/audio"
	"umbasa.net/seraph/api-gateway/auth"
	"umbasa.net/seraph/api-gateway/download"
	"umbasa.net/seraph/api-gateway/gallery"
	"umbasa.net/seraph/api-gateway/gateway"
	"umbasa.net/seraph/api-gateway/jobs"
	"umbasa.net/seraph/api-gateway/music"
	"umbasa.net/seraph/api-gateway/preview"
	"umbasa.net/seraph/api-gateway/search"
	"umbasa.net/seraph/api-gateway/services"
	"umbasa.net/seraph/api-gateway/shares"
	"umbasa.net/seraph/api-gateway/spaces"
	"umbasa.net/seraph/api-gateway/subsonic"
	"umbasa.net/seraph/api-gateway/webdav"
	"umbasa.net/seraph/config"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/messaging"
	"umbasa.net/seraph/mongodb"
	servicediscovery "umbasa.net/seraph/service-discovery"
	"umbasa.net/seraph/tracing"
)

func main() {
	fx.New(
		logging.Module,
		messaging.Module,
		config.Module,
		mongodb.Module,
		tracing.Module,
		servicediscovery.Module,
		gateway.Module,
		agents.Module,
		audio.Module,
		auth.Module,
		logging.FxLogger(),

		download.Module,
		gallery.Module,
		jobs.Module,
		music.Module,
		preview.Module,
		search.Module,
		spaces.Module,
		services.Module,
		shares.Module,
		subsonic.Module,
		webdav.Module,

		fx.Provide(auth.NewMigrations),
		fx.Decorate(func(viper *viper.Viper) *viper.Viper {
			viper.SetDefault("tracing.serviceName", "api-gateway")
			return viper
		}),
		fx.Decorate(func(client *mongo.Client, viper *viper.Viper) *mongo.Client {
			viper.SetDefault("mongo.db", "seraph-auth")
			return client
		}),
		fx.Invoke(func(g gateway.Gateway) {
			// required to bootstrap the Gateway
		}),
	).Run()
}
