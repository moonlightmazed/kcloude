package mq

import (
	"encoding/json"

	"github.com/IBM/sarama"

	"kcloude/kcloude-common/logger"
)

// Producer 是可选的 Kafka 异步生产者。brokers 为空时返回 nil。
type Producer struct {
	producer sarama.AsyncProducer
	topic    string
}

func New(brokers []string, topic string) *Producer {
	if len(brokers) == 0 {
		return nil
	}
	cfg := sarama.NewConfig()
	cfg.Producer.Return.Successes = false
	cfg.Producer.Return.Errors = true
	cfg.Producer.RequiredAcks = sarama.WaitForLocal
	cfg.Producer.Retry.Max = 1
	p, err := sarama.NewAsyncProducer(brokers, cfg)
	if err != nil {
		logger.Printf("[mq] kafka %v 不可用，已跳过消息发送: %v", brokers, err)
		return nil
	}
	prod := &Producer{producer: p, topic: topic}
	go prod.drainErrors()
	return prod
}

func (p *Producer) drainErrors() {
	for err := range p.producer.Errors() {
		logger.Printf("[mq] kafka 发送失败 topic=%s: %v", err.Msg.Topic, err.Err)
	}
}

// Publish 异步发送 JSON 消息，失败只记日志，不阻塞业务。
func (p *Producer) Publish(key string, payload any) {
	if p == nil {
		return
	}
	body, err := json.Marshal(payload)
	if err != nil {
		logger.Printf("[mq] 序列化消息失败: %v", err)
		return
	}
	msg := &sarama.ProducerMessage{
		Topic: p.topic,
		Key:   sarama.StringEncoder(key),
		Value: sarama.ByteEncoder(body),
	}
	p.producer.Input() <- msg
}

func (p *Producer) Close() {
	if p == nil {
		return
	}
	if err := p.producer.Close(); err != nil {
		logger.Printf("[mq] 关闭 kafka 失败: %v", err)
	}
}
