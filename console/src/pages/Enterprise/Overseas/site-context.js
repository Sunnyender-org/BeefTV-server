export * from '../../../helpers/site-context';
// Only imported by the DEV-only enterprise copies, never by the overseas site.
export const isGlobalSiteHost = () => true;
export const globalConsolePath = () => '/console';
export { enterpriseDocsOrigin as globalDocsOrigin } from '../../../helpers/site-context';
