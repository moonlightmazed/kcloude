package mq

import (
	"context"
	"encoding/json"
	"sync"
	"time"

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
	select {
	case p.producer.Input() <- msg:
	default:
		logger.Printf("[mq] kafka 发送队列已满，丢弃消息 topic=%s key=%s", p.topic, key)
	}
}

func (p *Producer) Close() {
	if p == nil {
		return
	}
	if err := p.producer.Close(); err != nil {
		logger.Printf("[mq] 关闭 kafka 失败: %v", err)
	}
}

// Consumer 是可选 Kafka 消费者，基于 consumer group 按持久化 offset 消费并在断线后自动重连。
// brokers 为空时返回 nil，不影响主服务运行。
type Consumer struct {
	brokers []string
	topic   string
	groupID string
	handler func([]byte) error

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	once   sync.Once
}

func NewConsumer(brokers []string, topic string, handler func([]byte) error) *Consumer {
	if len(brokers) == 0 || topic == "" || handler == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &Consumer{
		brokers: brokers,
		topic:   topic,
		groupID: "kcloude-" + topic,
		handler: handler,
		ctx:     ctx,
		cancel:  cancel,
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.run()
	}()
	return c
}

func consumerGroupConfig() *sarama.Config {
	cfg := sarama.NewConfig()
	cfg.Consumer.Return.Errors = true
	cfg.Consumer.Offsets.Initial = sarama.OffsetOldest
	cfg.Consumer.Offsets.AutoCommit.Enable = true
	cfg.Consumer.Offsets.AutoCommit.Interval = time.Second
	cfg.Consumer.Group.Rebalance.GroupStrategies = []sarama.BalanceStrategy{sarama.NewBalanceStrategyRoundRobin()}
	return cfg
}

type consumerGroupHandler struct {
	handler func([]byte) error
}

func (h *consumerGroupHandler) Setup(sarama.ConsumerGroupSession) error   { return nil }
func (h *consumerGroupHandler) Cleanup(sarama.ConsumerGroupSession) error { return nil }

// maxConsumeRetries 是单条消息的最大处理次数；持续失败的消息会被跳过，避免毒消息卡死整个分区。
const maxConsumeRetries = 3

func (h *consumerGroupHandler) ConsumeClaim(session sarama.ConsumerGroupSession, claim sarama.ConsumerGroupClaim) error {
	for {
		select {
		case msg, ok := <-claim.Messages():
			if !ok {
				return nil
			}
			var err error
			for attempt := 1; attempt <= maxConsumeRetries; attempt++ {
				if err = h.handler(msg.Value); err == nil {
					break
				}
				logger.Printf("[mq] 消费消息失败 topic=%s partition=%d offset=%d 第 %d/%d 次: %v",
					msg.Topic, msg.Partition, msg.Offset, attempt, maxConsumeRetries, err)
				// 退避期间尊重会话取消，避免重平衡时长时间占用 Claim。
				select {
				case <-time.After(time.Duration(attempt) * time.Second):
				case <-session.Context().Done():
					return nil
				}
			}
			if err != nil {
				// 持续失败（多半是消息本身无法处理）：记录后跳过，防止同一 offset 无限重试阻塞后续消息。
				logger.Printf("[mq] 消息处理连续失败，已跳过 topic=%s partition=%d offset=%d: %v",
					msg.Topic, msg.Partition, msg.Offset, err)
			}
			session.MarkMessage(msg, "")
		case <-session.Context().Done():
			return nil
		}
	}
}

func (c *Consumer) waitRetry() bool {
	select {
	case <-time.After(5 * time.Second):
		return true
	case <-c.ctx.Done():
		return false
	}
}

func (c *Consumer) run() {
	handler := &consumerGroupHandler{handler: c.handler}
	for {
		if c.ctx.Err() != nil {
			return
		}
		group, err := sarama.NewConsumerGroup(c.brokers, c.groupID, consumerGroupConfig())
		if err != nil {
			logger.Printf("[mq] kafka %v 消费者初始化失败，稍后重试: %v", c.brokers, err)
			if !c.waitRetry() {
				return
			}
			continue
		}
		errCh := group.Errors()
		go func() {
			for {
				select {
				case err, ok := <-errCh:
					if !ok {
						return
					}
					if err != nil {
						logger.Printf("[mq] kafka 消费错误 topic=%s: %v", c.topic, err)
					}
				case <-c.ctx.Done():
					return
				}
			}
		}()
		for {
			if err := group.Consume(c.ctx, []string{c.topic}, handler); err != nil {
				if c.ctx.Err() != nil {
					break
				}
				logger.Printf("[mq] kafka 消费 topic=%s 失败，将重试: %v", c.topic, err)
				break
			}
			if c.ctx.Err() != nil {
				break
			}
		}
		_ = group.Close()
		if c.ctx.Err() != nil {
			return
		}
		if !c.waitRetry() {
			return
		}
	}
}

func (c *Consumer) Close() {
	if c == nil {
		return
	}
	c.once.Do(func() {
		c.cancel()
		c.wg.Wait()
	})
}
