# QQ 系统表情资源

`faces.zip` 只包含按 QQ 表情编号命名的 PNG/APNG，由 Go 在编译时嵌入。资源来自 QQ 客户端的系统表情目录及腾讯的表情资源服务（wa.qq.com、qzonestyle.gtimg.cn），新版编号参考 [QFace](https://github.com/koishijs/QFace) 索引。图片针对聊天显示做了尺寸优化，保留动画。没有打包聊天记录或个人表情收藏。

QQ 表情图像权利归原权利人所有，代码的 AGPL 许可证不覆盖这些图片。

维护者如需更新资源，可在仓库根目录运行 `python3 deploy/pack-faces.py /path/to/numbered-png`，再执行 Go 测试并重新构建。打包脚本使用固定时间戳，输入文件名格式为 `s277.png`。

新增资源放在 `extra/` 目录，同样编译进程序。536「秋秋跨年」使用本项目绘制的跨年庆祝动图，538 至 543 使用腾讯提供的表情图转换为 APNG。
