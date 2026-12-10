import { TrimApp } from '../vendor/trim-web-app.js';

let sdk;
export const getHost = () => sdk ||= new TrimApp();
export async function openAuthorization() {
  let timer;
  try {
    getHost();
    await Promise.race([sdk.ready(), new Promise((_, reject) => {
      timer = setTimeout(() => reject(new Error('无法连接飞牛，请从飞牛桌面打开应用，或在应用中心进入 QuarkDrive 设置的“访问权限”。')), 5000);
    })]);
    if (sdk.isStandaloneWeb) throw new Error('请在飞牛应用中心打开 QuarkDrive 的设置，进入“访问权限”添加目录授权。');
    await sdk.openAppSetting();
  } finally { clearTimeout(timer); }
}

