# Grafana → Slack 멈춤 알림

Pushgateway 는 마지막 값을 계속 내보내므로, 보드가 죽으면 그래프가 끊기지
않고 **수평선**이 된다. 온도값만으로는 멈춤을 바로 알 수 없어서 Pushgateway 가
자동으로 기록하는 `push_time_seconds`(마지막 push 시각)를 감시한다.

규칙 파일: [`grafana/provisioning/alerting/esp32-freeze.yaml`](../grafana/provisioning/alerting/esp32-freeze.yaml)

| 규칙 | 조건 | 의미 |
|------|------|------|
| ESP32 push 멈춤 | 마지막 push 후 5분 초과가 1분 지속 (또는 데이터 없음) | 보드·WiFi·Pushgateway 중 하나가 멈춤 |
| ESP32 온도값 고정 | push 는 정상인데 온도가 30분간 변화 없음 | AHT20 센서 또는 배선 문제 |

복구되면 Slack 으로 복구 메시지가 온다. 계속 멈춰 있으면 4시간마다 다시 알린다.
펌웨어는 약 4분간 push 에 실패하면 스스로 재부팅하므로, 이 알림은 보통 자동
복구가 늦어지거나 실패했다는 뜻이다.

## 설정

Grafana 11 이상 기준 (11.6.0 에서 검증).

1. Slack 에서 <https://api.slack.com/apps> → *Create New App* →
   *Incoming Webhooks* 를 켜고 채널을 골라 webhook URL 을 만든다. URL 은
   비밀값이므로 저장소에 커밋하지 않는다.
2. Grafana 의 Prometheus 데이터 소스 UID 를 확인한다. *Connections → Data
   sources → Prometheus* 를 열었을 때 주소의 `/datasources/edit/<UID>` 부분이다.
3. Grafana **서버 프로세스**에 환경 변수를 준다.

   ```
   SLACK_WEBHOOK_URL=https://hooks.slack.com/services/...
   PROMETHEUS_DS_UID=<UID>
   ```

4. 규칙 파일을 Grafana 의 `provisioning/alerting/` 에 두고 재시작한다. Docker
   라면 다음 볼륨을 추가한다.

   ```
   -v $PWD/grafana/provisioning/alerting:/etc/grafana/provisioning/alerting:ro
   ```

5. *Alerting → Contact points → esp32-slack → Test* 로 Slack 수신을 확인한다.

알림 정책(notification policy) 트리는 건드리지 않는다. 각 규칙이
`esp32-slack` 으로 직접 보내므로 기존 알림 설정은 그대로 유지된다.

## 조건

- Prometheus 의 pushgateway scrape 에 `honor_labels: true` 가 있어야 한다.
  없으면 `job` / `instance` 라벨이 덮여 보드를 구분할 수 없다.
- 온도 메트릭 이름은 펌웨어가 보내는 `aht20_temperature_celsius` 를 쓴다.
- 더 이상 쓰지 않는 보드의 그룹이 Pushgateway 에 남아 있으면 계속 알린다.
  Pushgateway 화면에서 해당 그룹을 삭제한다.
