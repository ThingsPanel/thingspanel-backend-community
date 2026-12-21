# 用 sktime 接入一个本地 Python 算法

这是可选的单机示例。移动平均、趋势预测、异常检测不依赖 Python。运行示例需支持 Unix 域套接字，Python 工作进程与平台后端以同一账号运行。以下命令从后端仓库根目录执行。

```sh
python3.12 -m venv .venv-sktime
.venv-sktime/bin/python -m pip install -r docs/sktime/requirements.txt
mkdir -p "$HOME/.thingspanel/run"
chmod 700 "$HOME/.thingspanel/run"
export TP_SKTIME_SOCKET="$HOME/.thingspanel/run/drift.sock"
.venv-sktime/bin/python docs/sktime/worker.py
```

在另一个终端设置相同的 TP_SKTIME_SOCKET，运行以下检查。将相同变量写入后端服务的启动环境，再启动或重启后端。多副本每个实例都要配置对应的本地工作进程。容器部署需要共享套接字目录及账号权限。

```sh
export TP_SKTIME_SOCKET="$HOME/.thingspanel/run/drift.sock"
go test ./internal/algorithm -run TestSktimeWorker -count=1
```

打开平台「资源中心 → 算法 → 全部算法」，安装 sktime 漂移预测。选择模板或设备绑定数值型输入，窗口为 3，输出为 algo_drift。按相同时间间隔依次上报 10、12、14，查看运行日志与遥测值 16。安装记录属于当前租户。部署 Python 依赖与安装算法是两个独立步骤。未设置变量时此算法不出现在本地目录。

## 更换模型

每次请求为一行 JSON，例如 `{"samples":[10,12,14]}`，从旧到新排列。返回单个有限数值 `{"value":16}`。平台按绑定关系处理结果，工作进程无需数据库权限或平台令牌。示例使用 NaiveForecaster 的 drift 策略，对整个窗口拟合并预测下一点。普通趋势预测使用最小二乘法，两者在非线性数据上的结果可能不同。

仅适用于短时、低频、单变量推理。每个后端进程最多同时请求 4 次，单次总时限 150 毫秒，超时记录失败，不补零。首次请求或主机负载较高时可能超时。上线前应在目标机器预热并连续验证实际延迟。若经常超时，应改用异步任务，避免放宽时限阻塞遥测。工作进程停止时，配置不会被清除。重新启动前如有残留套接字，请先确认没有进程使用。不要把用户提供的模型文件直接加载进工作进程。

其他单输入单输出算法可参考 worker.py 的 predict 函数和 internal/algorithm/sktime.go 的注册方式，使用独立 ID 与套接字。训练、长耗时任务、多变量对齐和多步输出需要单独设计离线训练、异步调度和结果映射。不要在遥测事务中执行长耗时任务。
