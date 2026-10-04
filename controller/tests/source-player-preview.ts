import {restoreConnectionToken} from '../src/connectionBridge';import {directProvider} from '../src/api/musicProvider';import {createDirectApi} from '../src/api/directApi';
(window as any).MusicCoreHost={request:(window as any).fixtureHost};
await restoreConnectionToken();const provider=directProvider()!;(window as any).sourceReady={provider,api:createDirectApi(provider)};
