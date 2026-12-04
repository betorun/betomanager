# frozen_string_literal: true

# Bisorun (ADR 0023) : la page de mise en service de Chatwoot
# (/installation/onboarding, création du premier administrateur et du
# compte) ne s'ouvre qu'avec le jeton donné par la console. Le lien
# ?bisorun_setup=<jeton> pose un cookie (empreinte du jeton, jamais le jeton)
# puis renvoie vers la page sans le jeton dans l'adresse.
require 'openssl'

class BisorunSetupGate
  PATH = %r{\A/installation/onboarding/?\z}
  COOKIE = 'bisorun_setup'

  def initialize(app)
    @app = app
  end

  def call(env)
    return @app.call(env) unless PATH.match?(env['PATH_INFO'].to_s)

    token = ENV.fetch('BISORUN_SETUP_TOKEN', '').to_s
    return closed if token.empty?

    req = Rack::Request.new(env)
    mark = OpenSSL::HMAC.hexdigest('SHA256', token, 'bisorun-setup')
    given = req.GET[COOKIE].to_s
    if !given.empty?
      return closed unless Rack::Utils.secure_compare(given, token)

      res = Rack::Response.new([], 303, 'location' => '/installation/onboarding', 'cache-control' => 'no-store')
      res.set_cookie(COOKIE, value: mark, path: '/installation', httponly: true, secure: req.ssl?, same_site: :strict)
      return res.finish
    end
    return @app.call(env) if Rack::Utils.secure_compare(req.cookies[COOKIE].to_s, mark)

    closed
  end

  private

  def closed
    [403, { 'content-type' => 'text/plain; charset=utf-8', 'cache-control' => 'no-store' },
     ["Installation fermée : ouvrez le lien de la console Bisorun.\nSetup closed: open the link from the Bisorun console.\n"]]
  end
end

Rails.application.config.middleware.insert_before 0, BisorunSetupGate
