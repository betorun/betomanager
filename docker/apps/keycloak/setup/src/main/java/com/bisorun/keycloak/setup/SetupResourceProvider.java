package com.bisorun.keycloak.setup;

import org.keycloak.models.KeycloakSession;
import org.keycloak.services.resource.RealmResourceProvider;

public class SetupResourceProvider implements RealmResourceProvider {
    private final KeycloakSession session;

    public SetupResourceProvider(KeycloakSession session) {
        this.session = session;
    }

    @Override
    public Object getResource() {
        return new SetupResource(session);
    }

    @Override
    public void close() {
    }
}
