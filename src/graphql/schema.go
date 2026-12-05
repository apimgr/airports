package graphql

// Schema is the human-readable GraphQL schema string for the Airports
// API. Per AI.md PART 14 it MUST stay in sync with the resolvers in
// resolvers.go and with the OpenAPI spec in ../swagger/annotations.go.
const BaseSchema = `# Airports API GraphQL schema
type Airport {
  id: String!
  icao: String
  iata: String
  name: String
  city: String
  state: String
  country: String
  elevation: Int
  lat: Float
  lon: Float
  type: String
  tz: String
}

type AirportWithDistance {
  id: String!
  icao: String
  iata: String
  name: String
  city: String
  state: String
  country: String
  elevation: Int
  lat: Float
  lon: Float
  type: String
  tz: String
  distance: Float
  distanceUnit: String
}

type Stats {
  totalAirports: Int
  countries: Int
  cities: Int
  withIata: Int
}

type GeoLocation {
  ip: String
  country: String
  countryName: String
  region: String
  regionName: String
  city: String
  latitude: Float
  longitude: Float
  timezone: String
  postalCode: String
  asn: Int
  asnOrg: String
}

type HomepageItem {
  id: String!
  label: String!
  url: String!
  description: String!
}

type HomepageAction {
  id: String!
  label: String!
  url: String!
  primary: Boolean!
}

type HomepageSection {
  id: String!
  title: String!
  description: String!
  items: [HomepageItem!]
  component: String
}

type Homepage {
  title: String!
  description: String!
  actions: [HomepageAction!]!
  sections: [HomepageSection!]!
}

type Settings {
  theme: String!
  cors: [String!]!
  metrics: Boolean!
}

type GeoIPAirportsNearby {
  location: GeoLocation!
  nearbyAirports: [AirportWithDistance!]!
  radius: Float!
  radiusUnit: String!
  units: String!
}

type Coordinate {
  lat: Float!
  lon: Float!
}

type NearbyAirportsResult {
  data: [AirportWithDistance!]!
  center: Coordinate!
  radius: Float!
  radiusUnit: String!
  units: String!
  count: Int!
}

type BoundingBoxResult {
  data: [Airport!]!
  count: Int!
}

type AutocompleteResult {
  suggestions: [Airport!]!
  query: String!
}

type APIInfoEndpoints {
  airports: String!
  search: String!
  nearby: String!
  within: String!
  autocomplete: String!
  airport: String!
  geoip: String!
  stats: String!
  countries: String!
  swagger: String!
  graphql: String!
  healthz: String!
  autodiscover: String!
}

type APIInfo {
  name: String!
  version: String!
  description: String!
  endpoints: APIInfoEndpoints!
  documentation: String!
}

type CLIRelease {
  version: String!
  url: String!
  sha256: String!
}

type CLIReleaseEntry {
  key: String!
  value: CLIRelease!
}

type NamedCount {
  key: String!
  value: Int!
}

type AutodiscoverAPI {
  currentVersion: String!
}

type Autodiscover {
  name: String!
  version: String!
  api: AutodiscoverAPI!
  cliVersions: [CLIReleaseEntry!]!
  cliMinVersion: String!
  urls: [String!]!
  onion: String
  i2p: String
}

type NamedHealthCheck {
  name: String!
  status: String!
  message: String
}

type NamedHealthStat {
  name: String!
  value: Int!
}

type HealthSelfHealing {
  enabled: Boolean!
  exhausted: Boolean!
  attempts: Int!
  lastAttempt: String
  nextAttempt: String
}

type HealthMaintenance {
  reason: String!
  message: String!
  since: String!
  selfHealing: HealthSelfHealing!
}

type HealthProject {
  name: String!
  tagline: String!
  description: String!
}

type HealthBuild {
  commit: String!
  date: String!
}

type HealthCache {
  fallback: Boolean!
}

type HealthTor {
  enabled: Boolean!
  running: Boolean!
  status: String!
  hostname: String!
}

type HealthI2P {
  enabled: Boolean!
  running: Boolean!
  status: String!
  state: String!
  hostname: String!
  provider: String!
}

type HealthFeatures {
  tor: HealthTor!
  i2p: HealthI2P!
  geoip: String!
  cache: HealthCache!
}

type Health {
  project: HealthProject!
  status: String!
  degradedReasons: [String!]
  pendingRestart: Boolean
  restartReason: [String!]
  maintenance: HealthMaintenance
  version: String!
  goVersion: String!
  build: HealthBuild!
  uptime: String!
  mode: String!
  timestamp: String!
  features: HealthFeatures!
  checks: [NamedHealthCheck!]!
  stats: [NamedHealthStat!]!
}

type ContactCondition {
  field: String!
  in: [String!]
  equals: String
}

type ContactLengthCondition {
  prefix: String!
  maxLength: Int!
}

type ServerDocument {
  title: String!
  content: String!
  format: String!
}

type DPOContact {
  name: String!
  email: String!
  privacyUrl: String!
}

type HelpPage {
  title: String!
  path: String!
}

type ServerHelp {
  title: String!
  content: String!
  format: String!
  pages: [HelpPage!]!
}

type MCPAuth {
  scheme: String!
}

type MCPTool {
  name: String!
  description: String!
}

type ServerMCPHelp {
  enabled: Boolean!
  url: String!
  aliases: [String!]!
  auth: MCPAuth!
  tools: [MCPTool!]!
  project: String!
}

type ServerContactField {
  name: String!
  type: String!
  required: Boolean
  maxLength: Int
  requiredWhen: ContactCondition
  maxLengthWhen: [ContactLengthCondition!]
  options: [String!]
  label: String
}

type ServerContactCaptcha {
  provider: String
  captchaId: String
  question: String
  siteKey: String
  fallback: ContactCaptchaFallback
}

type ContactCaptchaFallback {
  provider: String!
  captchaId: String
  question: String
}

type ServerContact {
  fields: [ServerContactField!]!
  captcha: ServerContactCaptcha
  formToken: String
  types: [String!]!
  securityUrl: String
  abuseEmail: String
}

type ServerSecurityContact {
  type: String!
  value: String!
}

type ServerSecurityPGP {
  available: Boolean!
  url: String
  fingerprint: String
}

type ServerSecurity {
  contacts: [ServerSecurityContact!]!
  expires: String!
  pgp: ServerSecurityPGP!
  policyUrl: String!
  thanksUrl: String!
  reportUrl: String
}

type ServerSecurityPolicy {
  policy: String!
}

type ServerSecurityThanks {
  entries: [SecurityAcknowledgment!]!
}

type SecurityAcknowledgment {
  credit: String!
  date: String!
  severity: String!
}

type PrivacySummary {
  dataStoredOnServer: Boolean!
  dataSold: Boolean!
  userControl: Boolean!
}

type PrivacyCookieCategory {
  enabled: Boolean!
  description: String!
}

type PrivacyCookies {
  essential: PrivacyCookieCategory!
  preferences: PrivacyCookieCategory!
  analytics: PrivacyCookieCategory!
}

type PrivacySharing {
  condition: String!
  when: String!
  data: String!
  description: String!
}

type PrivacyData {
  sold: Boolean!
  storedOnServer: Boolean!
  sharing: [PrivacySharing!]!
}

type PrivacyTracking {
  enabled: Boolean!
  type: String!
  typeName: String!
}

type PrivacyRetention {
  period: String!
  exportAvailable: Boolean!
  deletionAvailable: Boolean!
}

type PrivacyService {
  name: String!
  purpose: String!
  dataSent: String!
  policyUrl: String
}

type PrivacyThirdParty {
  services: [PrivacyService!]!
}

type PrivacyCCPA {
  applicable: Boolean!
  optOutUrl: String!
  userOptedOut: Boolean!
}

type PrivacyContent {
  consentMessage: String!
  dataUsage: String!
  dataSecurity: String!
}

type PublicPrivacy {
  summary: PrivacySummary!
  cookies: PrivacyCookies!
  data: PrivacyData!
  tracking: PrivacyTracking!
  retention: PrivacyRetention!
  thirdParty: PrivacyThirdParty!
  ccpa: PrivacyCCPA!
  content: PrivacyContent!
}

type OpenAPIInfo {
  title: String!
  version: String!
  description: String
  termsOfService: String
}

type OpenAPIServer {
  url: String!
  description: String
}

type OpenAPIParameter {
  name: String!
  in: String!
  required: Boolean
  description: String
  schema: OpenAPISchema
}

type OpenAPIStringListEntry {
  key: String!
  value: [String!]!
}

type OpenAPISecurityRequirement {
  schemes: [OpenAPIStringListEntry!]!
}

type OpenAPISchema {
  ref: String
  type: String
  format: String
  description: String
  enum: [String!]
  properties: [OpenAPIPropertyEntry!]
  required: [String!]
  items: OpenAPISchema
  additionalProperties: OpenAPISchema
  additionalPropertiesAllowed: Boolean
  nullable: Boolean
}

type OpenAPIPropertyEntry {
  key: String!
  value: OpenAPISchema!
}

type OpenAPISchemaEntry {
  key: String!
  value: OpenAPISchema!
}

type OpenAPISecurityScheme {
  type: String!
  scheme: String
  bearerFormat: String
  description: String
}

type OpenAPISecuritySchemeEntry {
  key: String!
  value: OpenAPISecurityScheme!
}

type OpenAPIComponents {
  schemas: [OpenAPISchemaEntry!]!
  securitySchemes: [OpenAPISecuritySchemeEntry!]!
}

type OpenAPIContent {
  schema: OpenAPISchema
}

type OpenAPIContentEntry {
  key: String!
  value: OpenAPIContent!
}

type OpenAPIResponse {
  description: String!
  content: [OpenAPIContentEntry!]
}

type OpenAPIResponseEntry {
  key: String!
  value: OpenAPIResponse!
}

type OpenAPIRequestBody {
  description: String
  required: Boolean
  content: [OpenAPIContentEntry!]!
}

type OpenAPIOperation {
  tags: [String!]
  summary: String
  description: String
  operationId: String
  parameters: [OpenAPIParameter!]
  requestBody: OpenAPIRequestBody
  responses: [OpenAPIResponseEntry!]!
  deprecated: Boolean
  security: [OpenAPISecurityRequirement!]
  xMountedWhen: String
  xBinary: String
}

type OpenAPIPathItem {
  get: OpenAPIOperation
  post: OpenAPIOperation
  put: OpenAPIOperation
  patch: OpenAPIOperation
  delete: OpenAPIOperation
  head: OpenAPIOperation
  options: OpenAPIOperation
  summary: String
  description: String
  parameters: [OpenAPIParameter!]
}

type OpenAPIPathEntry {
  key: String!
  value: OpenAPIPathItem!
}

type OpenAPITag {
  name: String!
  description: String
}

type OpenAPIDocument {
  openapi: String!
  info: OpenAPIInfo!
  servers: [OpenAPIServer!]!
  paths: [OpenAPIPathEntry!]!
  components: OpenAPIComponents!
  security: [OpenAPISecurityRequirement!]
  tags: [OpenAPITag!]
}

type Query {
  homepage: Homepage!
  settings: Settings!
  airport(ident: String!): Airport
  airports(limit: Int = 250, page: Int = 1): [Airport!]!
  searchAirports(q: String!, limit: Int = 50, page: Int = 1): [Airport!]!
  nearbyAirports(lat: Float!, lon: Float!, radius: Float = 50, limit: Int = 20, units: String): NearbyAirportsResult!
  airportsWithin(latMin: Float!, latMax: Float!, lonMin: Float!, lonMax: Float!): BoundingBoxResult!
  autocompleteAirports(q: String!, limit: Int = 10): AutocompleteResult!
  countries: [NamedCount!]!
  statesCountry(country: String!): [NamedCount!]!
  airportStats: Stats
  geoipCaller: GeoLocation
  geoipLookup(ip: String!): GeoLocation
  geoipAirportsNearby(ip: String, radius: Float = 100, limit: Int = 10, units: String): GeoIPAirportsNearby
  apiAutodiscover: Autodiscover!
  wellKnownLlmsTxt: String!
  securityTxt: String!
  llmsTxt: String!
  get: APIInfo!
  health: Health!
  serverAbout: ServerDocument!
  serverDpo: DPOContact!
  serverHelp: ServerHelp!
  serverHelpMcp: ServerMCPHelp!
  serverPrivacy: PublicPrivacy!
  serverSecurity: ServerSecurity!
  serverSecurityPolicy: ServerSecurityPolicy!
  serverSecurityThanks: ServerSecurityThanks!
  serverTerms: ServerDocument!
}
`

// Schema is the English GraphQL schema snapshot used by the generator.
var Schema = SchemaForLanguage("en")

// SchemaForLanguage adds translated descriptions to every GraphQL type and field.
func SchemaForLanguage(lang string) string {
	translated, err := schemaDescriptions(lang)
	if err != nil {
		return BaseSchema
	}
	return translated
}
